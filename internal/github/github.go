package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/dshills/prism/internal/diffutil"
	"github.com/dshills/prism/internal/output"
	"github.com/dshills/prism/internal/review"
)

const defaultAPIURL = "https://api.github.com"

// Client provides access to the GitHub REST API.
type Client struct {
	token   string
	apiURL  string
	httpCli *http.Client
}

// NewClient creates a new GitHub client. Requires GITHUB_TOKEN env var.
func NewClient() (*Client, error) {
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		return nil, fmt.Errorf("GITHUB_TOKEN environment variable is not set")
	}

	apiURL := os.Getenv("GITHUB_API_URL")
	if apiURL == "" {
		apiURL = defaultAPIURL
	}
	apiURL = strings.TrimRight(apiURL, "/")

	return &Client{
		token:   token,
		apiURL:  apiURL,
		httpCli: &http.Client{Timeout: 60 * time.Second},
	}, nil
}

// GetPRDiff fetches the diff for a pull request.
func (c *Client) GetPRDiff(ctx context.Context, owner, repo string, prNumber int) (string, error) {
	return c.getPR(ctx, owner, repo, prNumber, "application/vnd.github.v3.diff")
}

// PullRequest is what a pull request says about its change.
type PullRequest struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Base  struct {
		SHA string `json:"sha"`
	} `json:"base"`
}

// GetPR fetches a pull request.
func (c *Client) GetPR(ctx context.Context, owner, repo string, prNumber int) (PullRequest, error) {
	var pr PullRequest
	body, err := c.getPR(ctx, owner, repo, prNumber, "application/vnd.github+json")
	if err != nil {
		return pr, err
	}
	if err := json.Unmarshal([]byte(body), &pr); err != nil {
		return pr, fmt.Errorf("reading PR #%d: %w", prNumber, err)
	}
	return pr, nil
}

// getPR fetches a pull request in the form accept names.
func (c *Client) getPR(ctx context.Context, owner, repo string, prNumber int, accept string) (string, error) {
	status, body, err := c.get(ctx, fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, prNumber), accept)
	switch {
	case err != nil:
		return "", fmt.Errorf("fetching PR: %w", err)
	case status == http.StatusNotFound:
		return "", fmt.Errorf("PR #%d not found in %s/%s", prNumber, owner, repo)
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return "", fmt.Errorf("authentication failed: %s", body)
	case status != http.StatusOK:
		return "", fmt.Errorf("GitHub API error (status %d): %s", status, body)
	}
	return body, nil
}

// ReadFiles reads the text of the files at paths as they are at ref. Paths
// that ref does not have are left out.
func (c *Client) ReadFiles(ctx context.Context, owner, repo, ref string, paths []string) (map[string]string, error) {
	base := fmt.Sprintf("/repos/%s/%s", owner, repo)
	status, body, err := c.get(ctx, base+"/git/trees/"+url.PathEscape(ref)+"?recursive=1", "application/vnd.github+json")
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("GitHub API error (status %d)", status)
	}
	var tree struct {
		Truncated bool `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"tree"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(body), &tree)
	}
	if err == nil && tree.Truncated {
		err = errors.New("the repository has too many files for GitHub to list")
	}
	if err != nil {
		return nil, fmt.Errorf("listing files at %s: %w", ref, err)
	}
	out := map[string]string{}
	for _, f := range tree.Tree {
		if f.Type != "blob" || !slices.Contains(paths, f.Path) {
			continue
		}
		status, text, err := c.get(ctx, base+"/git/blobs/"+f.SHA, "application/vnd.github.raw+json")
		if err == nil && status != http.StatusOK {
			err = fmt.Errorf("GitHub API error (status %d)", status)
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", f.Path, err)
		}
		out[f.Path] = text
	}
	return out, nil
}

// get is one API request's status and body.
func (c *Client) get(ctx context.Context, path, accept string) (status int, body string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiURL+path, nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", accept)
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data), err
}

// ReviewComment represents an inline comment on a PR review.
type ReviewComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

// ReviewRequest represents a PR review to post.
type ReviewRequest struct {
	Body     string          `json:"body"`
	Event    string          `json:"event"`
	Comments []ReviewComment `json:"comments"`
}

// PostReview posts a pull request review with inline comments.
func (c *Client) PostReview(ctx context.Context, owner, repo string, prNumber int, review ReviewRequest) error {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/reviews", c.apiURL, owner, repo, prNumber)

	payload, err := json.Marshal(review)
	if err != nil {
		return fmt.Errorf("marshaling review: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpCli.Do(req)
	if err != nil {
		return fmt.Errorf("posting review: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}

	if resp.StatusCode == 422 {
		return fmt.Errorf("GitHub rejected review (422): %s", string(body))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub API error (status %d): %s", resp.StatusCode, string(body))
	}

	return nil
}

// CommentableLines is the lines a review comment can be placed on, by file:
// the new side's lines a pull request diff shows, added or context. GitHub
// refuses a whole review when one of its comments is on any other line.
func CommentableLines(diff string) map[string]map[int]bool {
	out := map[string]map[int]bool{}
	for _, section := range diffutil.SplitSections(diff) {
		path := diffutil.PathFromSection(section)
		if path == "" {
			continue
		}
		lines := out[path]
		if lines == nil {
			lines = map[int]bool{}
			out[path] = lines
		}
		for _, l := range diffutil.PostImageLines(section) {
			if !l.Removed {
				lines[l.NewLine] = true
			}
		}
	}
	return out
}

// BuildGitHubReview converts review findings into a GitHub PR review request.
// diffFiles is the set of files in the PR diff. Findings for files not in the diff
// are included in the summary body only.
func BuildGitHubReview(findings []review.Finding, diffFiles map[string]bool) ReviewRequest {
	return buildReview(findings, func(path string, line int) bool { return diffFiles[path] })
}

// BuildGitHubReviewForDiff is BuildGitHubReview placing inline only the
// findings on a line the pull request's diff shows (CommentableLines); the
// rest go in the summary.
func BuildGitHubReviewForDiff(findings []review.Finding, diff string) ReviewRequest {
	lines := CommentableLines(diff)
	return buildReview(findings, func(path string, line int) bool { return lines[path][line] })
}

// buildReview builds the review, placing a finding inline when inline
// allows its path and line.
func buildReview(findings []review.Finding, inline func(path string, line int) bool) ReviewRequest {
	var high, medium, low int
	var bodyComments []string
	comments := []ReviewComment{} // sent as [], not null, when there are none

	for _, f := range findings {
		switch f.Severity {
		case review.SeverityHigh:
			high++
		case review.SeverityMedium:
			medium++
		case review.SeverityLow:
			low++
		}

		// Check if finding has a valid location in the diff
		if len(f.Locations) > 0 && f.Locations[0].Path != "" {
			loc := f.Locations[0]
			line := loc.Lines.End
			if line == 0 || !inline(loc.Path, line) {
				line = loc.Lines.Start
			}
			if line == 0 || !inline(loc.Path, line) {
				// No line, or not one the diff shows — include in body
				bodyComments = append(bodyComments, formatFindingBody(f))
				continue
			}

			body := formatInlineComment(f)
			comments = append(comments, ReviewComment{
				Path: loc.Path,
				Line: line,
				Body: body,
			})
		} else {
			bodyComments = append(bodyComments, formatFindingBody(f))
		}
	}

	// Build summary body
	var sb strings.Builder
	sb.WriteString("## Prism Code Review\n\n")
	sb.WriteString("| Severity | Count |\n|----------|-------|\n")
	fmt.Fprintf(&sb, "| High | %d |\n", high)
	fmt.Fprintf(&sb, "| Medium | %d |\n", medium)
	fmt.Fprintf(&sb, "| Low | %d |\n\n", low)

	if len(bodyComments) > 0 {
		sb.WriteString("### General Findings\n\n")
		for _, c := range bodyComments {
			sb.WriteString(c)
			sb.WriteString("\n\n")
		}
	}

	return ReviewRequest{
		Body:     sb.String(),
		Event:    "COMMENT",
		Comments: comments,
	}
}

func formatInlineComment(f review.Finding) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "**%s** (%s, %s, confidence: %.0f%%)\n\n", f.Title, f.Severity, f.Category, f.Confidence*100)
	sb.WriteString(f.Message)
	if f.Suggestion != "" {
		fmt.Fprintf(&sb, "\n\n**Suggestion:**\n%s", output.CodeFence("", f.Suggestion))
	}
	return sb.String()
}

func formatFindingBody(f review.Finding) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "- **%s** (%s, %s): %s", f.Title, f.Severity, f.Category, f.Message)
	if f.Suggestion != "" {
		fmt.Fprintf(&sb, " — *Suggestion: %s*", f.Suggestion)
	}
	return sb.String()
}

// DetectRepo parses owner/repo from the git remote origin URL.
func DetectRepo() (owner, repo string, err error) {
	out, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		return "", "", fmt.Errorf("cannot detect repo: git remote get-url origin failed: %w", err)
	}
	return ParseRemoteURL(strings.TrimSpace(string(out)))
}

// ParseRemoteURL extracts owner/repo from a git remote URL: https, ssh:// or
// the scp-like "git@host:owner/repo".
func ParseRemoteURL(remote string) (owner, repo string, err error) {
	path := ""
	if strings.Contains(remote, "://") {
		if u, err := url.Parse(remote); err == nil {
			path = u.Path
		}
	} else {
		_, path, _ = strings.Cut(remote, ":")
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 2 {
		owner, repo = parts[0], strings.TrimSuffix(parts[1], ".git")
	}
	if owner == "" || repo == "" {
		return "", "", fmt.Errorf("cannot parse owner/repo from remote URL: %s", redactUserinfo(remote))
	}
	return owner, repo, nil
}

// redactUserinfo hides the token a remote can carry. It does not parse the
// URL, which may be the one that could not be parsed.
func redactUserinfo(remote string) string {
	at := strings.LastIndex(remote, "@")
	if at < 0 {
		return remote
	}
	scheme := ""
	if s, _, ok := strings.Cut(remote[:at], "://"); ok {
		scheme = s + "://"
	}
	return scheme + "xxxxx" + remote[at:]
}
