package review

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dshills/prism/internal/gitctx"
)

// ---------------------------------------------------------------------------
// FR-6: Go compile claims
// ---------------------------------------------------------------------------

var compileClaimTags = []string{"compiler-error", "compile-error", "compilation"}

var compileClaimRE = regexp.MustCompile(`(?i)\b(does not|doesn't|won't|will not|fails? to) compile\b|\bcompil(e|ation) (error|failure)\b|\bundefined: |\bhas no (field or )?method\b|\bnot declared\b`)

// isCompileClaim reports whether a finding asserts that Go code does not
// compile.
func isCompileClaim(f Finding) bool {
	if !strings.HasSuffix(primaryLoc(f).Path, ".go") {
		return false
	}
	for _, t := range f.Tags {
		if slices.Contains(compileClaimTags, strings.ToLower(t)) {
			return true
		}
	}
	// The title states the claim. A message may merely discuss compilation
	// (a finding about a build check, say), and treating that as a claim
	// would let vet discard a finding that asserts nothing about compiling.
	return compileClaimRE.MatchString(f.Title)
}

// GitRunner runs git in dir and reports whether it exited 0, with stdout.
type GitRunner interface {
	Run(ctx context.Context, dir string, args ...string) (stdout string, err error)
}

// GoRunner runs the go tool in a package directory.
type GoRunner interface {
	Available() bool
	Vet(ctx context.Context, dir string) error
	// PackageFiles lists the file names go vet compiles in dir under the
	// current platform and build tags (library, cgo and both kinds of test
	// file).
	PackageFiles(ctx context.Context, dir string) ([]string, error)
}

// TreeEnv is what the compile check needs to know about the working tree.
type TreeEnv struct {
	RepoRoot          string
	Mode              string // unstaged, staged, commit, range, codebase, snippet
	TipRev            string // the reviewed end revision (commit and range modes)
	Git               GitRunner
	Go                GoRunner
	PerPackageTimeout time.Duration
	TotalBudget       time.Duration
	// ModuleRoot returns the repo-relative directory of the Go module that
	// holds dir ("." for the repo root). nil means ".".
	ModuleRoot func(dir string) string
	// LocalDeps reports whether the module at mod builds against code outside
	// itself: a go.work workspace, or a replace directive to a local path.
	// nil means no.
	LocalDeps func(mod string) bool
}

// treeEnvFor builds the compile check's environment; a variable so tests can
// substitute fakes.
var treeEnvFor = newTreeEnv

// newTreeEnv derives the environment for a real review.
func newTreeEnv(diff gitctx.DiffResult) TreeEnv {
	env := TreeEnv{
		RepoRoot:          diff.Repo.Root,
		Mode:              diff.Mode,
		Git:               execGit{},
		Go:                execGo{},
		PerPackageTimeout: 60 * time.Second,
		TotalBudget:       120 * time.Second,
		ModuleRoot:        moduleRootOnDisk(diff.Repo.Root),
		LocalDeps:         localDepsOnDisk(diff.Repo.Root),
	}
	switch diff.Mode {
	case "commit":
		env.TipRev = diff.Range
	case "range":
		env.TipRev = rangeTip(diff.Range)
	}
	return env
}

// rangeTip is the right-hand side of "A..B" or "A...B", or HEAD when omitted.
func rangeTip(r string) string {
	for _, sep := range []string{"...", ".."} {
		if i := strings.Index(r, sep); i >= 0 {
			if tip := r[i+len(sep):]; tip != "" {
				return tip
			}
			return "HEAD"
		}
	}
	if r == "" {
		return "HEAD"
	}
	return r
}

// verifyCompileClaims discards Go compile-claim findings whose package vets
// cleanly, when the working tree holds exactly the reviewed code (FR-6).
func verifyCompileClaims(ctx context.Context, findings []Finding, env TreeEnv) (kept []Finding, discarded []Discard) {
	kept = make([]Finding, 0, len(findings))
	discarded = []Discard{}
	vetResult := map[string]error{}     // per directory, memoised
	treeMatch := map[string]bool{}      // per module, memoised
	buildFiles := map[string][]string{} // per directory, memoised
	var spent time.Duration
	for _, f := range findings {
		if !isCompileClaim(f) {
			kept = append(kept, f)
			continue
		}
		file := primaryLoc(f).Path
		dir := path.Dir(file)
		mod := "."
		if env.ModuleRoot != nil {
			mod = env.ModuleRoot(dir)
		}
		matches, known := treeMatch[mod]
		if !known && env.RepoRoot != "" && env.Go != nil && env.Go.Available() {
			matches = treeMatches(ctx, env, mod)
			treeMatch[mod] = matches
		}
		if matches {
			// A file excluded by build constraints is not compiled by vet, so a
			// clean vet says nothing about it. go list runs under the same
			// per-package timeout and total budget as vet, once per directory.
			files, listed := buildFiles[dir]
			if !listed {
				if env.TotalBudget > 0 && spent >= env.TotalBudget {
					files = nil
				} else {
					lctx, cancel := context.WithTimeout(ctx, stepTimeout(env, spent))
					start := time.Now()
					files, _ = env.Go.PackageFiles(lctx, filepath.Join(env.RepoRoot, filepath.FromSlash(dir)))
					spent += time.Since(start)
					cancel()
				}
				buildFiles[dir] = files
			}
			matches = slices.Contains(files, path.Base(file))
		}
		if !matches {
			f.Tags = addTag(f.Tags, TagUnverified)
			kept = append(kept, f)
			continue
		}
		err, memo := vetResult[dir]
		if !memo {
			if env.TotalBudget > 0 && spent >= env.TotalBudget {
				f.Tags = addTag(f.Tags, TagUnverified)
				kept = append(kept, f)
				continue
			}
			vctx, cancel := context.WithTimeout(ctx, stepTimeout(env, spent))
			start := time.Now()
			err = env.Go.Vet(vctx, filepath.Join(env.RepoRoot, filepath.FromSlash(dir)))
			spent += time.Since(start)
			if vctx.Err() != nil {
				err = vctx.Err()
			}
			cancel()
			vetResult[dir] = err
		}
		switch {
		case err == nil:
			discarded = append(discarded, Discard{Finding: f, Reason: "package compiles: go vet passed in " + dir})
		case errors.Is(err, context.DeadlineExceeded):
			f.Tags = addTag(f.Tags, TagUnverified)
			kept = append(kept, f)
		default:
			f.Tags = addTag(f.Tags, TagVetFailed)
			kept = append(kept, f)
		}
	}
	return kept, discarded
}

// treeMatches reports whether the working tree holds exactly the reviewed
// version of the Go module rooted at mod (repo-relative), per the FR-6 table.
// go vet compiles the package and everything it imports, and the build can
// read cgo and assembly sources and go:embed assets, so every tracked file in
// the module must match the reviewed version. No untracked compile input may
// be present either, ignored ones included: vet compiles an ignored generated
// file just the same.
func treeMatches(ctx context.Context, env TreeEnv, mod string) bool {
	tracked := trackedInputPathspecs(mod)
	clean := func(args ...string) bool {
		_, err := env.Git.Run(ctx, env.RepoRoot, append(args, tracked...)...)
		return err == nil
	}
	noUntracked := func() bool {
		// Any untracked file the repo does not ignore, anywhere in the module,
		// could be an embed asset or source: no match.
		out, err := env.Git.Run(ctx, env.RepoRoot, "ls-files", "--others", "--exclude-standard", "--", trackedInputPathspecs(mod)[0])
		if err != nil || strings.TrimSpace(out) != "" {
			return false
		}
		// Ignored files count only when they are compile inputs (an ignored
		// generated .go file); build outputs such as binaries do not.
		args := append([]string{"ls-files", "--others", "--ignored", "--exclude-standard", "--"}, untrackedInputPathspecs(mod)...)
		out, err = env.Git.Run(ctx, env.RepoRoot, args...)
		return err == nil && strings.TrimSpace(out) == ""
	}
	// A workspace, or a replace directive to a local directory, pulls in code
	// outside this module that the checks above do not cover.
	if env.LocalDeps != nil && env.LocalDeps(mod) {
		return false
	}
	switch env.Mode {
	case "unstaged", "codebase":
		// Both review the working tree itself.
		return noUntracked()
	case "staged":
		return noUntracked() && clean("diff", "--quiet", "--")
	case "commit", "range":
		// The working tree matches the reviewed tip for this module, whether
		// or not the tip is HEAD.
		return env.TipRev != "" && noUntracked() && clean("diff", "--quiet", env.TipRev, "--")
	default: // snippet, or anything unknown
		return false
	}
}

// modPrefix is mod as a pathspec prefix ("" for the repo root).
func modPrefix(mod string) string {
	if mod == "." || mod == "" {
		return ""
	}
	return mod + "/"
}

// trackedInputPathspecs covers every file in the module, plus a workspace
// file at the repo root.
func trackedInputPathspecs(mod string) []string {
	p := modPrefix(mod)
	whole := ":(glob)" + p + "**"
	if p == "" {
		whole = ":(glob)**"
	}
	return []string{whole, ":(glob)go.work", ":(glob)go.work.sum"}
}

// untrackedInputPathspecs covers the untracked files that can change whether
// the module compiles. Other untracked files (notes, scratch output) do not.
func untrackedInputPathspecs(mod string) []string {
	p := modPrefix(mod)
	var out []string
	for _, ext := range []string{"go", "c", "h", "s", "S", "syso"} {
		out = append(out, ":(glob)"+p+"**/*."+ext)
	}
	return append(out, ":(glob)"+p+"**/go.mod", ":(glob)go.work")
}

// localDepsOnDisk reports a go.work at the repo root, or a go.mod replace
// directive whose target is a local path ("./" or "../").
func localDepsOnDisk(repoRoot string) func(mod string) bool {
	return func(mod string) bool {
		if _, err := os.Stat(filepath.Join(repoRoot, "go.work")); err == nil {
			return true
		}
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(mod), "go.mod"))
		if err != nil {
			return false
		}
		return localReplaceRE.Match(data)
	}
}

var localReplaceRE = regexp.MustCompile(`(?m)=>\s*\.\.?/`)

// moduleRootOnDisk finds the nearest directory at or above dir holding a
// go.mod, within the repository; "." when none is found below the root.
func moduleRootOnDisk(repoRoot string) func(dir string) string {
	return func(dir string) string {
		for d := dir; ; d = path.Dir(d) {
			if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(d), "go.mod")); err == nil {
				return d
			}
			if d == "." || d == "/" || d == "" {
				return "."
			}
		}
	}
}

type execGit struct{}

func (execGit) Run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitctx.Env(ctx) // nil: the process's
	out, err := cmd.Output()
	return string(out), err
}

type execGo struct{}

func (execGo) Available() bool {
	_, err := exec.LookPath("go")
	return err == nil
}

func (execGo) PackageFiles(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-f",
		`{{join .GoFiles " "}} {{join .CgoFiles " "}} {{join .TestGoFiles " "}} {{join .XTestGoFiles " "}}`, ".")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

func (execGo) Vet(ctx context.Context, dir string) error {
	cmd := exec.CommandContext(ctx, "go", "vet", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go vet: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// stepTimeout is the per-package timeout, cut to what is left of the total
// budget so a late command cannot overrun it.
func stepTimeout(env TreeEnv, spent time.Duration) time.Duration {
	if env.TotalBudget <= 0 {
		return env.PerPackageTimeout
	}
	return min(env.PerPackageTimeout, env.TotalBudget-spent)
}
