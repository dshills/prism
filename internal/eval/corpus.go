// Package eval compares review models on a standard corpus of seeded bugs
// (`prism eval`). Each case is a change committed to a scratch repository and
// reviewed as `prism review commit HEAD` would review it. Findings are scored
// against the bugs the case seeds, and a case with no bugs is a control, on
// which any medium or high finding is a false positive.
package eval

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
)

//go:embed testdata/corpus
var corpusFS embed.FS

const corpusRoot = "testdata/corpus"

// defaultTolerance is how many lines from a bug's anchor a finding may be
// and still catch it.
const defaultTolerance = 4

// Case is one change in the corpus: before/ is committed, after/ is laid
// over it and committed, and the review is of that commit.
type Case struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	// Tier is "easy" (the default: a small change with a well-known bug)
	// or "hard" (subtle semantics, a bug that spans files, or one needle in
	// a large diff), so the two can be scored apart.
	Tier string `json:"tier,omitempty"`
	Bugs []Bug  `json:"bugs"`
}

// Tiers are the case tiers, easiest first.
var Tiers = []string{"easy", "hard"}

// TierName is the case's tier, "easy" when unset.
func (c Case) TierName() string {
	if c.Tier == "" {
		return "easy"
	}
	return c.Tier
}

// Control reports whether the case is a correct change with no bugs.
func (c Case) Control() bool { return len(c.Bugs) == 0 }

// Bug is a bug seeded in a case's after/ tree. A finding catches it when one
// of its locations is in Path and overlaps the Tolerance lines around the
// line holding Anchor, and its title, message or suggestion contains one of
// Keywords. The keywords keep a finding about a neighbouring line from
// being credited with the bug.
type Bug struct {
	Loc
	Summary  string   `json:"summary"`
	Keywords []string `json:"keywords"`
	// Also are other places a finding may point at and still catch the
	// bug: the other side of a bug that spans two files, say.
	Also []Loc  `json:"also,omitempty"`
	ID   string `json:"id"`
}

// Loc is a place in a case's after/ tree: the line holding Anchor in Path,
// and the Tolerance lines around it.
type Loc struct {
	Path      string `json:"path"`
	Anchor    string `json:"anchor"`
	Tolerance int    `json:"tolerance,omitempty"`
	// Line is the anchor's line in the after/ file, found on load.
	Line int `json:"-"`
}

// Locs are every place a finding may catch the bug.
func (b Bug) Locs() []Loc { return append([]Loc{b.Loc}, b.Also...) }

// LoadCorpus reads the built-in corpus and finds each bug's anchor line,
// which must occur exactly once in its file.
func LoadCorpus() ([]Case, error) {
	data, err := corpusFS.ReadFile(corpusRoot + "/cases.json")
	if err != nil {
		return nil, err
	}
	var cases []Case
	if err := json.Unmarshal(data, &cases); err != nil {
		return nil, fmt.Errorf("corpus cases.json: %w", err)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("corpus cases.json: no cases")
	}
	seen := map[string]bool{}
	for i := range cases {
		c := &cases[i]
		if c.Tier != "" && !slices.Contains(Tiers, c.Tier) {
			return nil, fmt.Errorf("corpus %s: tier %q is not one of %v", c.ID, c.Tier, Tiers)
		}
		ids := []string{c.ID}
		for _, b := range c.Bugs {
			ids = append(ids, b.ID)
		}
		for _, id := range ids {
			if id == "" || seen[id] {
				return nil, fmt.Errorf("corpus: empty or duplicate id %q", id)
			}
			seen[id] = true
		}
		for j := range c.Bugs {
			b := &c.Bugs[j]
			if len(b.Keywords) == 0 {
				return nil, fmt.Errorf("corpus %s: no keywords", b.ID)
			}
			if err := resolveAnchor(c.ID, b.ID, &b.Loc); err != nil {
				return nil, err
			}
			for k := range b.Also {
				if err := resolveAnchor(c.ID, b.ID, &b.Also[k]); err != nil {
					return nil, err
				}
			}
		}
	}
	return cases, nil
}

// resolveAnchor finds loc's anchor line, which must occur exactly once in
// its file.
func resolveAnchor(caseID, bugID string, loc *Loc) error {
	if loc.Tolerance == 0 {
		loc.Tolerance = defaultTolerance
	}
	src, err := corpusFS.ReadFile(path.Join(corpusRoot, caseID, "after", loc.Path))
	if err != nil {
		return fmt.Errorf("corpus %s: %w", bugID, err)
	}
	for n, line := range strings.Split(string(src), "\n") {
		if strings.Contains(line, loc.Anchor) {
			if loc.Line != 0 {
				return fmt.Errorf("corpus %s: anchor %q is on lines %d and %d of %s", bugID, loc.Anchor, loc.Line, n+1, loc.Path)
			}
			loc.Line = n + 1
		}
	}
	if loc.Line == 0 {
		return fmt.Errorf("corpus %s: anchor %q not in %s", bugID, loc.Anchor, loc.Path)
	}
	return nil
}

// Materialize builds the case in a new git repository at dir: before/
// committed, then after/ laid over it and committed. Nothing from the
// user's git config (hooks, signing, templates, excludes) takes part.
func Materialize(ctx context.Context, c Case, dir string) error {
	git := func(args ...string) error {
		base := []string{"-C", dir, "-c", "user.name=prism-eval", "-c", "user.email=eval@prism.invalid",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}
		cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
		cmd.Env = gitEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: git %s: %v: %s", c.ID, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := git("init", "-q"); err != nil {
		return err
	}
	for _, side := range []string{"before", "after"} {
		if err := copyTree(path.Join(corpusRoot, c.ID, side), dir); err != nil {
			return fmt.Errorf("%s: %w", c.ID, err)
		}
		if err := git("add", "-A"); err != nil {
			return err
		}
		// A neutral message: a description is for people choosing cases,
		// not a hint to the reviewer.
		if err := git("commit", "-q", "--no-verify", "--allow-empty", "-m", side); err != nil {
			return err
		}
	}
	return nil
}

// gitEnv is the environment for git: the process's without any GIT_
// variable, since those can point git at another repository or configure
// it (a git hook that runs prism sets several), and without the user's
// global and system config.
func gitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
}

// copyTree copies the corpus files under root into dir. A Go module's
// go.mod is stored as go.mod.txt, since a go.mod would make the corpus a
// module of its own, which go:embed cannot include.
func copyTree(root, dir string) error {
	return fs.WalkDir(corpusFS, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, root+"/")
		if path.Base(rel) == "go.mod.txt" {
			rel = path.Join(path.Dir(rel), "go.mod")
		}
		data, err := corpusFS.ReadFile(p)
		if err != nil {
			return err
		}
		out := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	})
}

// chdirMu serializes CaseDiff's working-directory changes.
var chdirMu sync.Mutex

// CaseDiff is the review input for a case materialized at dir: its HEAD
// commit, as `prism review commit HEAD` reads it. gitctx reads the
// repository it runs in, so this changes the working directory for the
// call; it must not run alongside anything else that depends on it.
func CaseDiff(ctx context.Context, dir string, opts gitctx.DiffOptions) (gitctx.DiffResult, error) {
	chdirMu.Lock()
	defer chdirMu.Unlock()
	wd, err := os.Getwd()
	if err != nil {
		return gitctx.DiffResult{}, err
	}
	if err := os.Chdir(dir); err != nil {
		return gitctx.DiffResult{}, err
	}
	defer func() { _ = os.Chdir(wd) }()
	return gitctx.Commit(ctx, "HEAD", "", opts)
}

// DiffOptions are the diff options a review with cfg uses, as the CLI sets
// them.
func DiffOptions(cfg config.Config) gitctx.DiffOptions {
	return gitctx.DiffOptions{
		ContextLines:    cfg.ContextLines,
		MaxDiffBytes:    cfg.MaxDiffBytes,
		Include:         cfg.Include,
		Exclude:         cfg.Exclude,
		NoAutoExclude:   !cfg.ShouldAutoExclude(),
		FunctionContext: cfg.ShouldFunctionContext(),
	}
}
