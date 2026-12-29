package gitctx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dshills/prism/internal/related"
)

// Tree is the repository's files as a diff leaves them: the working tree, the
// index, or a revision. It is a related.Tree.
type Tree struct {
	ctx  context.Context
	root string
	// rev is the revision; "" is the index, unless working is set.
	rev     string
	working bool
}

const (
	// grepTimeout and grepBytes bound a search: related code is a help, and
	// not worth holding a review up for.
	grepTimeout = 10 * time.Second
	grepBytes   = 8 << 20
)

// ReviewedTree is the tree that d's change leads to. ok is false when there
// is none to search: a snippet, a pull request's diff, or a codebase review.
func ReviewedTree(ctx context.Context, d DiffResult) (tree *Tree, ok bool) {
	t := &Tree{ctx: ctx, root: d.Repo.Root}
	switch d.Mode {
	case "unstaged":
		t.working = true
	case "staged":
	case "commit":
		t.rev = d.Range
	case "range":
		if t.rev, ok = RangeTip(d.Range); !ok {
			t.working = true
		}
	default:
		return nil, false
	}
	return t, t.root != ""
}

// Grep implements related.Tree.
func (t *Tree) Grep(words, globs []string) ([]related.Hit, error) {
	ctx, cancel := context.WithTimeout(t.ctx, grepTimeout)
	defer cancel()
	args := []string{"-c", "core.quotePath=false", "grep", "-n", "-z", "-w", "-F", "-I", "--full-name", "--no-color"}
	switch {
	case t.working:
		args = append(args, "--untracked")
	case t.rev == "":
		args = append(args, "--cached")
	}
	for _, w := range words {
		args = append(args, "-e", w)
	}
	if t.rev != "" && !t.working {
		args = append(args, t.rev)
	}
	args = append(append(args, "--"), globs...)

	cmd := exec.CommandContext(ctx, "git", args...)
	applyRepo(ctx, cmd)
	cmd.Dir = t.root // search all of the repository, from wherever prism runs
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(stdout, grepBytes))
	if len(out) == grepBytes {
		cancel()
		_ = cmd.Wait()
		return nil, errors.New("git grep: too many matches")
	}
	if err = errors.Join(err, cmd.Wait()); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && len(out) == 0 {
			return nil, nil // no match
		}
		return nil, err
	}
	return parseGrep(out, t.rev), nil
}

// parseGrep reads git grep -n -z output, "[rev:]path NUL line NUL text".
func parseGrep(out []byte, rev string) []related.Hit {
	var hits []related.Hit
	for len(out) > 0 {
		var name, line, text []byte
		var ok bool
		if name, out, ok = bytes.Cut(out, []byte{0}); !ok {
			break
		}
		if line, out, ok = bytes.Cut(out, []byte{0}); !ok {
			break
		}
		text, out, _ = bytes.Cut(out, []byte{'\n'})
		n, err := strconv.Atoi(string(line))
		if err != nil {
			continue
		}
		p := string(name)
		if rev != "" {
			p = strings.TrimPrefix(p, rev+":")
		}
		hits = append(hits, related.Hit{Path: p, Line: n, Text: strings.TrimSuffix(string(text), "\r")})
	}
	slices.SortStableFunc(hits, func(a, b related.Hit) int { return strings.Compare(a.Path, b.Path) })
	return hits
}

// Read implements related.Tree.
func (t *Tree) Read(paths []string) map[string]string {
	if !t.working {
		return readBlobs(t.ctx, t.root, t.rev, paths, maxFileBytes)
	}
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		if data, ok := readSourceFile(resolveRepoPath(t.root, p)); ok {
			out[p] = string(data)
		}
	}
	return out
}
