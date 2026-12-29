package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/review"
)

func TestGetPRDiff(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("Authorization = %q, want %q", r.Header.Get("Authorization"), "Bearer test-token")
		}
		if r.Header.Get("Accept") != "application/vnd.github.v3.diff" {
			t.Errorf("Accept = %q, want %q", r.Header.Get("Accept"), "application/vnd.github.v3.diff")
		}
		if r.URL.Path != "/repos/owner/repo/pulls/42" {
			t.Errorf("Path = %q, want %q", r.URL.Path, "/repos/owner/repo/pulls/42")
		}
		_, _ = w.Write([]byte("diff --git a/file.go b/file.go\n"))
	}))
	defer server.Close()

	c := &Client{
		token:   "test-token",
		apiURL:  server.URL,
		httpCli: server.Client(),
	}

	diff, err := c.GetPRDiff(context.Background(), "owner", "repo", 42)
	if err != nil {
		t.Fatalf("GetPRDiff error: %v", err)
	}
	if diff != "diff --git a/file.go b/file.go\n" {
		t.Errorf("diff = %q", diff)
	}
}

func TestGetPRDiff_404(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	}))
	defer server.Close()

	c := &Client{
		token:   "test-token",
		apiURL:  server.URL,
		httpCli: server.Client(),
	}

	_, err := c.GetPRDiff(context.Background(), "owner", "repo", 99)
	if err == nil {
		t.Fatal("Expected error for 404")
	}
	if got := err.Error(); got != "PR #99 not found in owner/repo" {
		t.Errorf("error = %q", got)
	}
}

func TestGetPRDiff_401(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
	}))
	defer server.Close()

	c := &Client{
		token:   "bad-token",
		apiURL:  server.URL,
		httpCli: server.Client(),
	}

	_, err := c.GetPRDiff(context.Background(), "owner", "repo", 1)
	if err == nil {
		t.Fatal("Expected error for 401")
	}
	if got := err.Error(); got != `authentication failed: {"message":"Bad credentials"}` {
		t.Errorf("error = %q", got)
	}
}

func TestPostReview(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("Method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/repos/owner/repo/pulls/42/reviews" {
			t.Errorf("Path = %q", r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}

		var rev ReviewRequest
		if err := json.NewDecoder(r.Body).Decode(&rev); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if rev.Event != "COMMENT" {
			t.Errorf("Event = %q, want COMMENT", rev.Event)
		}
		if len(rev.Comments) != 1 {
			t.Errorf("Comments count = %d, want 1", len(rev.Comments))
		}

		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	defer server.Close()

	c := &Client{
		token:   "test-token",
		apiURL:  server.URL,
		httpCli: server.Client(),
	}

	err := c.PostReview(context.Background(), "owner", "repo", 42, ReviewRequest{
		Body:  "summary",
		Event: "COMMENT",
		Comments: []ReviewComment{
			{Path: "main.go", Line: 10, Body: "issue here"},
		},
	})
	if err != nil {
		t.Fatalf("PostReview error: %v", err)
	}
}

func TestParseRemoteURL(t *testing.T) {
	tests := []struct {
		name      string
		url       string
		wantOwner string
		wantRepo  string
		wantErr   bool
	}{
		{
			name:      "HTTPS",
			url:       "https://github.com/dshills/prism.git",
			wantOwner: "dshills",
			wantRepo:  "prism",
		},
		{
			name:      "HTTPS no .git",
			url:       "https://github.com/dshills/prism",
			wantOwner: "dshills",
			wantRepo:  "prism",
		},
		{
			name:      "SSH",
			url:       "git@github.com:dshills/prism.git",
			wantOwner: "dshills",
			wantRepo:  "prism",
		},
		{
			name:      "SSH no .git",
			url:       "git@github.com:dshills/prism",
			wantOwner: "dshills",
			wantRepo:  "prism",
		},
		{name: "dotted name", url: "https://github.com/vercel/next.js.git", wantOwner: "vercel", wantRepo: "next.js"},
		{name: "SSH dotted name", url: "git@github.com:vercel/next.js", wantOwner: "vercel", wantRepo: "next.js"},
		{name: "ssh URL", url: "ssh://git@github.com/dshills/prism.git", wantOwner: "dshills", wantRepo: "prism"},
		{name: "ssh URL with port", url: "ssh://git@ssh.github.com:443/dshills/prism.git", wantOwner: "dshills", wantRepo: "prism"},
		{name: "HTTPS with token", url: "https://x:tok@github.com/dshills/prism/", wantOwner: "dshills", wantRepo: "prism"},
		{name: "no repo", url: "https://github.com/dshills", wantErr: true},
		{
			name:    "invalid",
			url:     "not-a-url",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			owner, repo, err := ParseRemoteURL(tt.url)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if owner != tt.wantOwner {
				t.Errorf("owner = %q, want %q", owner, tt.wantOwner)
			}
			if repo != tt.wantRepo {
				t.Errorf("repo = %q, want %q", repo, tt.wantRepo)
			}
		})
	}
}

func TestBuildGitHubReview(t *testing.T) {
	findings := []review.Finding{
		{
			Severity:   review.SeverityHigh,
			Category:   review.CategoryBug,
			Title:      "Null pointer",
			Message:    "Possible nil dereference",
			Suggestion: "Add nil check",
			Confidence: 0.9,
			Locations: []review.Location{
				{Path: "main.go", Lines: review.LineRange{Start: 10, End: 12}},
			},
		},
		{
			Severity:   review.SeverityLow,
			Category:   review.CategoryStyle,
			Title:      "Naming",
			Message:    "Use camelCase",
			Confidence: 0.5,
			Locations:  []review.Location{},
		},
	}

	diffFiles := map[string]bool{"main.go": true}
	rev := BuildGitHubReview(findings, diffFiles)

	if rev.Event != "COMMENT" {
		t.Errorf("Event = %q, want COMMENT", rev.Event)
	}

	// One inline comment for the finding with a location in the diff
	if len(rev.Comments) != 1 {
		t.Fatalf("Comments count = %d, want 1", len(rev.Comments))
	}
	if rev.Comments[0].Path != "main.go" {
		t.Errorf("Comment path = %q", rev.Comments[0].Path)
	}
	if rev.Comments[0].Line != 12 {
		t.Errorf("Comment line = %d, want 12", rev.Comments[0].Line)
	}

	// Summary should include counts
	if !strings.Contains(rev.Body, "High") {
		t.Errorf("Summary should mention severity counts, got: %s", rev.Body)
	}
}

func TestCommentableLines(t *testing.T) {
	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -10,3 +20,4 @@ func f() {\n ctx\n-old\n+new\n+++ added\n ctx2\n" +
		"diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-a\n+b\n"
	got := CommentableLines(diff)
	for _, line := range []int{20, 21, 22, 23} {
		if !got["a.go"][line] {
			t.Errorf("a.go line %d not commentable", line)
		}
	}
	if got["a.go"][19] || got["a.go"][24] || !got["b.go"][1] || len(got["b.go"]) != 1 {
		t.Errorf("lines = %v", got)
	}
}

// A finding on a line the diff does not show goes in the summary.
func TestBuildGitHubReviewForDiff(t *testing.T) {
	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,2 @@\n x\n+y\n"
	at := func(line int) review.Finding {
		return review.Finding{Title: "t", Severity: review.SeverityHigh, Locations: []review.Location{{Path: "a.go", Lines: review.LineRange{Start: line, End: line}}}}
	}
	r := BuildGitHubReviewForDiff([]review.Finding{at(2), at(40)}, diff)
	if len(r.Comments) != 1 || r.Comments[0].Line != 2 || !strings.Contains(r.Body, "General Findings") {
		t.Errorf("review = %+v", r)
	}
}

// With nothing to place inline the comments are an empty list, not null, and
// a suggestion that holds a code fence stays inside its own.
func TestBuildGitHubReview_Payload(t *testing.T) {
	data, err := json.Marshal(BuildGitHubReviewForDiff(nil, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"comments":[]`) {
		t.Errorf("payload = %s", data)
	}
	body := formatInlineComment(review.Finding{Suggestion: "```go\nx()\n```"})
	if !strings.Contains(body, "````\n```go\nx()\n```\n````") {
		t.Errorf("comment = %q", body)
	}
}

func TestParseRemoteURL_ErrorHidesToken(t *testing.T) {
	for _, remote := range []string{
		"https://user:s3cret@github.com",
		"https://user:s3cret@github.com:port/owner/repo", // not a valid URL
		"https:user:s3cret@github.com",
		"s3cret@github.com",
	} {
		_, _, err := ParseRemoteURL(remote)
		if err == nil {
			t.Errorf("%s: no error", remote)
		} else if strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "github.com") {
			t.Errorf("%s: error %q", remote, err)
		}
	}
}

func TestReadFiles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/git/trees/base":
			_, _ = w.Write([]byte(`{"tree":[{"path":"REVIEW.md","type":"blob","sha":"1"},{"path":"a.go","type":"blob","sha":"2"},{"path":"CLAUDE.md","type":"tree","sha":"3"}]}`))
		case "/repos/o/r/git/blobs/1":
			_, _ = w.Write([]byte("Be strict."))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("GITHUB_TOKEN", "t")
	t.Setenv("GITHUB_API_URL", srv.URL)
	c, err := NewClient()
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ReadFiles(context.Background(), "o", "r", "base", []string{"REVIEW.md", "CLAUDE.md", "AGENTS.md"})
	if err != nil || len(got) != 1 || got["REVIEW.md"] != "Be strict." {
		t.Errorf("got %v, %v", got, err)
	}
}
