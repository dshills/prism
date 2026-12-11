package gitctx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
	"time"

	"github.com/dshills/prism/internal/diffutil"
	"github.com/dshills/prism/internal/pathglob"
)

// DiffOptions controls how diffs are gathered.
type DiffOptions struct {
	ContextLines int
	MaxDiffBytes int
	Include      []string
	Exclude      []string
	// FunctionContext widens each hunk to its whole enclosing function
	// (git diff --function-context), file by file within a growth limit,
	// so the model sees the signature and the code around a change.
	FunctionContext bool
	// NoAutoExclude keeps the files prism's own rules would leave out
	// (lockfiles, generated code, deletions; see autoExclude).
	NoAutoExclude bool
}

// DiffResult holds the collected diff and metadata.
type DiffResult struct {
	Diff  string
	Files []string
	Mode  string
	Range string
	Repo  RepoMeta
	// TruncatedBytes is how many bytes of the diff were cut at MaxDiffBytes
	// and so were never reviewed (0 when the diff fit).
	TruncatedBytes int
	// WidenedFiles counts the files whose hunks were widened to their
	// enclosing function (DiffOptions.FunctionContext).
	WidenedFiles int
	// Excluded lists the files prism's own rules left out of the diff, and
	// why. Leaving them out is policy, not a gap: the review is still
	// complete.
	Excluded []Excluded
}

// TruncationMarker is appended to a diff cut at MaxDiffBytes.
const TruncationMarker = "\n... (diff truncated at max-diff-bytes limit)\n"

// ReviewedBytes is the size of the diff text actually under review, without
// the truncation marker.
func (d DiffResult) ReviewedBytes() int {
	if d.TruncatedBytes > 0 && strings.HasSuffix(d.Diff, TruncationMarker) {
		return len(d.Diff) - len(TruncationMarker)
	}
	return len(d.Diff)
}

// RepoMeta contains git repository metadata.
type RepoMeta struct {
	Root   string
	Head   string
	Branch string
}

// repoMetaTimeout is the per-command deadline for GetRepoMeta git calls.
const repoMetaTimeout = 10 * time.Second

// GetRepoMeta collects repository metadata from git in a single rev-parse
// subprocess on the common path, falling back to --show-toplevel for repos
// with an unborn HEAD (no commits yet). Bounded by repoMetaTimeout to prevent
// indefinite hangs caused by locked indexes or filesystem issues.
func GetRepoMeta(ctx context.Context) (RepoMeta, error) {
	tCtx, tCancel := context.WithTimeout(ctx, repoMetaTimeout)
	defer tCancel()

	out, err := gitOutputCtx(tCtx, "rev-parse", "--show-toplevel", "HEAD", "--abbrev-ref", "HEAD")
	if err == nil {
		lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
		if len(lines) == 3 {
			return RepoMeta{
				Root:   strings.TrimSpace(lines[0]),
				Head:   strings.TrimSpace(lines[1]),
				Branch: strings.TrimSpace(lines[2]),
			}, nil
		}
	}

	rootOut, rerr := gitOutputCtx(tCtx, "rev-parse", "--show-toplevel")
	if rerr != nil {
		return RepoMeta{}, fmt.Errorf("not a git repository: %w", rerr)
	}
	meta := RepoMeta{Root: strings.TrimSpace(rootOut)}
	if err == nil {
		// Unusual multi-line output (e.g. a newline in the root path): fetch
		// HEAD and branch separately so metadata is still complete.
		if headOut, herr := gitOutputCtx(tCtx, "rev-parse", "HEAD"); herr == nil {
			meta.Head = strings.TrimSpace(headOut)
		}
		if branchOut, berr := gitOutputCtx(tCtx, "rev-parse", "--abbrev-ref", "HEAD"); berr == nil {
			meta.Branch = strings.TrimSpace(branchOut)
		}
	}
	return meta, nil
}

// Unstaged returns the diff of working tree vs index.
func Unstaged(ctx context.Context, opts DiffOptions) (DiffResult, error) {
	diff, widened, err := gitDiff(ctx, []string{"diff"}, opts)
	if err != nil {
		return DiffResult{}, fmt.Errorf("git diff: %w", err)
	}
	r, err := buildResult(ctx, diff, "unstaged", "", opts)
	r.WidenedFiles = widened
	return r, err
}

// Staged returns the diff of index vs HEAD.
func Staged(ctx context.Context, opts DiffOptions) (DiffResult, error) {
	diff, widened, err := gitDiff(ctx, []string{"diff", "--cached"}, opts)
	if err != nil {
		return DiffResult{}, fmt.Errorf("git diff --cached: %w", err)
	}
	r, err := buildResult(ctx, diff, "staged", "", opts)
	r.WidenedFiles = widened
	return r, err
}

// Commit returns the diff for a specific commit vs its parent.
func Commit(ctx context.Context, sha string, parent string, opts DiffOptions) (DiffResult, error) {
	if parent != "" {
		diff, widened, err := gitDiff(ctx, []string{"diff", parent, sha}, opts)
		if err != nil {
			return DiffResult{}, fmt.Errorf("git diff %s %s: %w", parent, sha, err)
		}
		r, err := buildResult(ctx, diff, "commit", sha, opts)
		r.WidenedFiles = widened
		return r, err
	}
	diff, widened, err := gitDiff(ctx, []string{"diff", sha + "~1", sha}, opts)
	if err != nil {
		widened = 0
		// Might be initial commit, try show. Every line of a first commit is
		// added, so the context-lines setting has nothing to change here.
		showArgs := append(append([]string{}, gitDiffConfigArgs...), "show", "--no-ext-diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", "--format=", sha, "--")
		diff, err = gitOutputCtx(ctx, showArgs...)
		if err != nil {
			return DiffResult{}, fmt.Errorf("git show %s: %w", sha, err)
		}
	}
	r, err := buildResult(ctx, diff, "commit", sha, opts)
	r.WidenedFiles = widened
	return r, err
}

// Range returns the combined diff for a revision range.
func Range(ctx context.Context, revRange string, mergeBase bool, opts DiffOptions) (DiffResult, error) {
	diffRange := revRange
	if mergeBase && strings.Contains(revRange, "..") && !strings.Contains(revRange, "...") {
		diffRange = strings.Replace(revRange, "..", "...", 1)
	}
	diff, widened, err := gitDiff(ctx, []string{"diff", diffRange}, opts)
	if err != nil {
		return DiffResult{}, fmt.Errorf("git diff %s: %w", revRange, err)
	}
	r, err := buildResult(ctx, diff, "range", revRange, opts)
	r.WidenedFiles = widened
	return r, err
}

// Snippet wraps raw content as a "diff" for review. If base is provided, computes a real diff.
func Snippet(content, path, lang, base string) (DiffResult, error) {
	var diff string
	if base != "" {
		tmpDir, err := os.MkdirTemp("", "prism-snippet-*")
		if err != nil {
			return DiffResult{}, fmt.Errorf("creating temp dir: %w", err)
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()

		aDir := filepath.Join(tmpDir, "a")
		bDir := filepath.Join(tmpDir, "b")
		baseName := filepath.Base(path)

		if err := os.MkdirAll(aDir, 0o755); err != nil {
			return DiffResult{}, err
		}
		if err := os.MkdirAll(bDir, 0o755); err != nil {
			return DiffResult{}, err
		}
		if err := os.WriteFile(filepath.Join(aDir, baseName), []byte(base), 0o644); err != nil {
			return DiffResult{}, err
		}
		if err := os.WriteFile(filepath.Join(bDir, baseName), []byte(content), 0o644); err != nil {
			return DiffResult{}, err
		}

		// git diff --no-index returns exit code 1 when files differ (expected).
		// Only treat it as an error if the output is empty AND there's an error.
		snippetArgs := append(append([]string{}, gitDiffConfigArgs...), "diff", "--no-ext-diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", "--no-index",
			filepath.Join(aDir, baseName),
			filepath.Join(bDir, baseName))
		diff, err = gitOutputCtx(context.Background(), snippetArgs...)
		if err != nil && diff == "" {
			return DiffResult{}, fmt.Errorf("git diff --no-index: %w", err)
		}
	} else {
		lines := strings.Split(content, "\n")
		var b strings.Builder
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n", path, path)
		fmt.Fprintf(&b, "new file mode 100644\n")
		fmt.Fprintf(&b, "--- /dev/null\n")
		fmt.Fprintf(&b, "+++ b/%s\n", path)
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
		for _, line := range lines {
			fmt.Fprintf(&b, "+%s\n", line)
		}
		diff = b.String()
	}

	return DiffResult{
		Diff:  diff,
		Files: []string{path},
		Mode:  "snippet",
	}, nil
}

// buildDiffArgs are the arguments every diff mode passes git. The include
// patterns are not among them: git's pathspecs read "**" differently from
// prism's globs (a "**/*.go" pathspec leaves out the files at the root), so
// the diff is filtered afterwards instead (selectPaths).
func buildDiffArgs(opts DiffOptions) []string {
	var args []string
	if opts.ContextLines > 0 {
		args = append(args, fmt.Sprintf("-U%d", opts.ContextLines))
	}
	return append(args, "--")
}

func buildResult(ctx context.Context, diff, mode, rangeStr string, opts DiffOptions) (DiffResult, error) {
	meta, err := GetRepoMeta(ctx)
	if err != nil {
		meta = RepoMeta{}
	}

	// Filter before truncating, so left-out files don't use the byte budget.
	diff = selectPaths(diff, opts)
	files := extractFiles(diff)

	var excluded []Excluded
	if !opts.NoAutoExclude {
		diff, excluded = autoExclude(diff, headsFor(ctx, meta.Root, mode, rangeStr))
		files = withoutExcluded(files, excluded)
	}

	truncated := 0
	if opts.MaxDiffBytes > 0 && len(diff) > opts.MaxDiffBytes {
		cut := opts.MaxDiffBytes
		for cut > 0 && !utf8.RuneStart(diff[cut]) {
			cut--
		}
		truncated = len(diff) - cut
		diff = diff[:cut] + TruncationMarker
		files = extractFiles(diff)
	}

	return DiffResult{
		Diff:           diff,
		Files:          files,
		Mode:           mode,
		Range:          rangeStr,
		Repo:           meta,
		TruncatedBytes: truncated,
		Excluded:       excluded,
	}, nil
}

// withoutExcluded is files less the excluded ones.
func withoutExcluded(files []string, excluded []Excluded) []string {
	if len(excluded) == 0 {
		return files
	}
	drop := make(map[string]bool, len(excluded))
	for _, e := range excluded {
		drop[e.Path] = true
	}
	out := files[:0:0]
	for _, f := range files {
		if !drop[f] {
			out = append(out, f)
		}
	}
	return out
}

func extractFiles(diff string) []string {
	var files []string
	seen := make(map[string]bool)
	for _, sec := range diffutil.SplitSections(diff) {
		f := diffutil.PathFromSection(sec)
		if f != "" && !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	return files
}

// selectPaths keeps the diff's sections for files the include patterns
// match (all files when there are none) and the exclude patterns do not. A
// section whose path cannot be read is kept.
func selectPaths(diff string, opts DiffOptions) string {
	if len(opts.Include) == 0 && len(opts.Exclude) == 0 {
		return diff
	}
	var kept []string
	for _, section := range diffutil.SplitSections(diff) {
		path := diffutil.PathFromSection(section)
		if path == "" || pathSelected(path, opts) {
			kept = append(kept, section)
		}
	}
	return strings.Join(kept, "")
}

// pathSelected reports whether the include and exclude patterns keep path.
func pathSelected(path string, opts DiffOptions) bool {
	if len(opts.Include) > 0 && !MatchesAny(path, opts.Include) {
		return false
	}
	return !MatchesAny(path, opts.Exclude)
}

// MatchesAny reports whether path matches any of the glob patterns
// (pathglob.MatchOrUnder): "**" matches any number of directories, a
// pattern without a slash matches the file name, and a pattern naming a
// directory matches everything in it.
func MatchesAny(path string, patterns []string) bool {
	for _, pattern := range patterns {
		if pathglob.MatchOrUnder(pattern, path) {
			return true
		}
	}
	return false
}

// maxFileBytes is the per-file size limit for codebase review.
const maxFileBytes = 1 << 20 // 1MB

// WalkFiles returns all git-tracked, non-binary files matching the
// include/exclude filters. Uses `git ls-files -z` for the file list and
// scans the first 512 bytes for null bytes to skip binary files.
func WalkFiles(opts DiffOptions) ([]string, error) {
	return walkTrackedFiles(context.Background(), opts, true)
}

func walkTrackedFiles(ctx context.Context, opts DiffOptions, filterBinary bool) ([]string, error) {
	out, err := gitOutputCtx(ctx, "-c", "core.quotepath=false", "ls-files", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	dir := repoDir(ctx)

	var files []string
	for _, line := range strings.Split(out, "\x00") {
		if line == "" {
			continue
		}
		if !pathSelected(line, opts) {
			continue
		}
		if filterBinary && isBinary(resolveRepoPath(dir, line)) {
			continue
		}
		files = append(files, line)
	}

	sort.Strings(files)
	return files, nil
}

func resolveRepoPath(dir, rel string) string {
	if dir != "" {
		return filepath.Join(dir, rel)
	}
	return rel
}

// isBinary detects binary files by scanning for null bytes in the first 512
// bytes — the same heuristic git uses. This avoids spawning a git subprocess
// per file (previously O(n) process launches for codebase mode).
func isBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true // treat unreadable files as binary to skip them
	}
	var buf [512]byte
	n, readErr := f.Read(buf[:])
	_ = f.Close()
	// io.EOF with n==0 means the file is empty — not binary.
	// Any other read error with no bytes means unreadable; treat as binary to skip.
	if readErr != nil && n == 0 {
		return readErr != io.EOF
	}
	return bytes.IndexByte(buf[:n], 0) >= 0
}

// readSourceFile opens path once, rejects empty, binary, or oversized
// (> maxFileBytes) files before loading the remainder into memory, and caps
// the read with io.LimitReader.
func readSourceFile(path string) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	if info, err := f.Stat(); err == nil {
		if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxFileBytes {
			return nil, false
		}
	}

	var head [512]byte
	n, err := f.Read(head[:])
	if n == 0 {
		return nil, false
	}
	if bytes.IndexByte(head[:n], 0) >= 0 {
		return nil, false
	}
	if err == io.EOF {
		return append([]byte(nil), head[:n]...), true
	}
	if err != nil {
		return nil, false
	}

	rest, err := io.ReadAll(io.LimitReader(f, int64(maxFileBytes-n+1)))
	if err != nil || n+len(rest) > maxFileBytes {
		return nil, false
	}
	data := make([]byte, n+len(rest))
	copy(data, head[:n])
	copy(data[n:], rest)
	return data, true
}

// codebaseWorkers is the number of concurrent file-read goroutines used by
// Codebase. Disk I/O is the bottleneck on most systems, so 16 concurrent
// reads saturates SSDs without thrashing spinning-disk page caches.
const codebaseWorkers = 16

// Codebase reads all tracked source files and assembles them as synthetic
// unified diffs. Returns a DiffResult with Mode="codebase".
//
// Reads run in parallel (up to codebaseWorkers goroutines) via a pipeline:
// each file gets a dedicated buffered channel; the assembly consumer reads
// results in sorted order and cancels the derived context once the byte
// budget is exhausted, causing queued goroutines to skip their file reads
// rather than loading data that will be discarded.
func Codebase(ctx context.Context, opts DiffOptions) (DiffResult, error) {
	meta, err := GetRepoMeta(ctx)
	if err != nil {
		return DiffResult{}, err
	}
	// Skip the sequential isBinary pre-scan: worker goroutines check the first
	// 512 bytes of each file in parallel after reading it once.
	files, err := walkTrackedFiles(ctx, opts, false)
	if err != nil {
		return DiffResult{}, err
	}
	dir := repoDir(ctx)
	var excluded []Excluded
	if !opts.NoAutoExclude {
		kept := files[:0:0]
		for _, f := range files {
			if reason := pathReason(f); reason != "" {
				excluded = append(excluded, Excluded{Path: f, Reason: reason})
				continue
			}
			kept = append(kept, f)
		}
		files = kept
	}

	// Derive a cancellable context so the consumer can abort queued reads.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type fileResult struct {
		section   string
		generated bool
	}

	sem := make(chan struct{}, codebaseWorkers)
	// One buffered channel per file: each producer sends exactly once, so
	// producers never block on send regardless of consumer progress.
	chans := make([]chan fileResult, len(files))
	for i := range chans {
		chans[i] = make(chan fileResult, 1)
	}

	launchDone := make(chan struct{})
	var wg sync.WaitGroup

	go func() {
		defer close(launchDone)
		for i, path := range files {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				// Budget exhausted. Goroutines for 0..i-1 fill their own
				// channels; fill i..n-1 here so the consumer never deadlocks.
				for j := i; j < len(files); j++ {
					chans[j] <- fileResult{}
				}
				wg.Wait()
				return
			}
			wg.Add(1)
			go func(i int, path string) {
				defer wg.Done()
				defer func() { <-sem }()
				if ctx.Err() != nil {
					chans[i] <- fileResult{}
					return
				}
				data, ok := readSourceFile(resolveRepoPath(dir, path))
				if !ok {
					chans[i] <- fileResult{}
					return
				}
				// Check generated header directly on raw prefix bytes before
				// formatting the section.
				if !opts.NoAutoExclude {
					headLen := min(len(data), 4096)
					if isGenerated(string(data[:headLen])) {
						chans[i] <- fileResult{generated: true}
						return
					}
				}
				chans[i] <- fileResult{section: diffutil.FormatFileSection(path, data)}
			}(i, path)
		}
		wg.Wait()
	}()

	// Consume results in sorted order, enforcing the byte budget.
	var combined strings.Builder
	var includedFiles []string
	totalBytes := 0
	truncatedBytes := 0
	for i, path := range files {
		r := <-chans[i]
		if r.generated {
			excluded = append(excluded, Excluded{Path: path, Reason: ReasonGenerated})
			continue
		}
		if r.section == "" {
			continue
		}
		if opts.MaxDiffBytes > 0 && totalBytes+len(r.section) > opts.MaxDiffBytes {
			cancel() // abort remaining goroutines immediately
			truncatedBytes += len(r.section)
			for j := i + 1; j < len(files); j++ {
				if info, err := os.Stat(resolveRepoPath(dir, files[j])); err == nil && info.Size() > 0 && info.Size() <= maxFileBytes {
					truncatedBytes += int(info.Size())
				}
			}
			break
		}
		combined.WriteString(r.section)
		includedFiles = append(includedFiles, path)
		totalBytes += len(r.section)
	}
	<-launchDone // wait for all goroutines before returning

	return DiffResult{
		Diff:           combined.String(),
		Files:          includedFiles,
		Mode:           "codebase",
		Repo:           meta,
		TruncatedBytes: truncatedBytes,
		Excluded:       excluded,
	}, nil
}

// CommitInfo holds a commit SHA and its subject line.
type CommitInfo struct {
	SHA     string
	Subject string
}

// ListCommits returns commits in a revision range, oldest first.
// In git rev-list, A..B is already merge-base-relative (commits reachable from
// B but not A), whereas A...B is symmetric difference; when the caller passes
// a three-dot range, --right-only restricts the list to commits on the right
// side so base-branch commits are not reviewed.
func ListCommits(revRange string, mergeBase bool) ([]CommitInfo, error) {
	return ListCommitsCtx(context.Background(), revRange, mergeBase)
}

// ListCommitsCtx returns commits in a revision range, oldest first, respecting
// ctx cancellation and WithRepo settings.
func ListCommitsCtx(ctx context.Context, revRange string, mergeBase bool) ([]CommitInfo, error) {
	_ = mergeBase // rev-list A..B already excludes commits reachable from A (the merge-base).
	args := []string{"rev-list", "--reverse", "--format=%s"}
	if strings.Contains(revRange, "...") {
		args = append(args, "--right-only")
	}
	args = append(args, revRange)

	// Use --format to get SHA and subject in a single git call.
	// Output format: "commit <sha>\n<subject>\n" per commit.
	out, err := gitOutputCtx(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("git rev-list %s: %w", revRange, err)
	}

	out = strings.TrimSpace(out)
	if out == "" {
		return nil, nil
	}

	lines := strings.Split(out, "\n")
	var commits []CommitInfo
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "commit ") {
			continue
		}
		sha := strings.TrimPrefix(line, "commit ")
		var subject string
		if i+1 < len(lines) {
			subject = strings.TrimSpace(lines[i+1])
			i++ // skip the subject line
		}
		commits = append(commits, CommitInfo{
			SHA:     sha,
			Subject: subject,
		})
	}
	return commits, nil
}

type repoKey struct{}

type repoSettings struct {
	dir string
	env []string
}

// WithRepo makes the git commands run with ctx run in dir (when not
// empty) instead of the working directory, and with env (when not nil)
// instead of the process environment. It is how a caller reads a
// repository other than the one it runs in without changing either for
// the whole process.
func WithRepo(ctx context.Context, dir string, env []string) context.Context {
	return context.WithValue(ctx, repoKey{}, repoSettings{dir: dir, env: env})
}

// Env is the environment WithRepo set on ctx for git, or nil for the
// process's.
func Env(ctx context.Context) []string {
	s, _ := ctx.Value(repoKey{}).(repoSettings)
	return s.env
}

func repoDir(ctx context.Context) string {
	s, _ := ctx.Value(repoKey{}).(repoSettings)
	return s.dir
}

// applyRepo gives cmd the directory and environment WithRepo set on ctx; a
// directory cmd already has stands.
func applyRepo(ctx context.Context, cmd *exec.Cmd) {
	s, ok := ctx.Value(repoKey{}).(repoSettings)
	if !ok {
		return
	}
	if s.dir != "" && cmd.Dir == "" {
		cmd.Dir = s.dir
	}
	if s.env != nil {
		cmd.Env = s.env
	}
}

// gitOutputCtx runs a git command respecting ctx cancellation and deadlines.
// Stderr is captured explicitly so error messages include git's diagnostics.
func gitOutputCtx(ctx context.Context, args ...string) (string, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", args...)
	applyRepo(ctx, cmd)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return string(out), fmt.Errorf("%w: %s", err, msg)
		}
		return string(out), err
	}
	return string(out), nil
}
