package output

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/dshills/prism/internal/review"
)

func TestJSONWriter(t *testing.T) {
	report := &review.Report{
		Tool:    "prism",
		Version: "1.0",
		RunID:   "test-run",
		Inputs:  review.InputInfo{Mode: "unstaged"},
		Repo:    review.RepoInfo{Root: "/tmp/repo", Head: "abc123", Branch: "main"},
		Summary: review.Summary{
			Counts:          review.SeverityCounts{High: 1},
			HighestSeverity: review.SeverityHigh,
		},
		Findings: []review.Finding{
			{
				ID:       "abc",
				Severity: review.SeverityHigh,
				Category: review.CategoryBug,
				Title:    "Test",
				Message:  "Test message",
				Locations: []review.Location{
					{Path: "main.go", Lines: review.LineRange{Start: 1, End: 1}},
				},
			},
		},
	}

	var buf bytes.Buffer
	w := &JSONWriter{}
	if err := w.Write(&buf, report); err != nil {
		t.Fatalf("Write error: %v", err)
	}

	// Verify it's valid JSON
	var parsed review.Report
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("Output is not valid JSON: %v", err)
	}

	if parsed.Tool != "prism" {
		t.Errorf("Tool = %q, want %q", parsed.Tool, "prism")
	}
	if len(parsed.Findings) != 1 {
		t.Errorf("Findings count = %d, want 1", len(parsed.Findings))
	}
	if parsed.Findings[0].Title != "Test" {
		t.Errorf("Finding title = %q, want %q", parsed.Findings[0].Title, "Test")
	}
}

func TestJSONWriter_CompactAndSlim(t *testing.T) {
	fullFinding := review.Finding{
		ID:         "id-1",
		Severity:   review.SeverityMedium,
		Category:   review.CategoryBug,
		Title:      "Ignored bug",
		Message:    "Very long verbose message body",
		Suggestion: "Very long suggestion",
		Evidence:   "code snippet",
		Confidence: 0.85,
		Locations:  []review.Location{{Path: "a.go", Lines: review.LineRange{Start: 10, End: 12}}},
	}
	report := &review.Report{
		Tool:     "prism",
		Version:  "1.0",
		Inputs:   review.InputInfo{Mode: "staged"},
		Findings: []review.Finding{},
		Discarded: []review.Discard{
			{Finding: fullFinding, Reason: "evidence not found"},
		},
		Suppressed: []review.Suppression{
			{Finding: fullFinding, Source: review.SuppressedByBaseline, Reason: "accepted"},
		},
		Delta: &review.DeltaSummary{
			Since:    "last",
			Resolved: []review.Finding{fullFinding},
		},
	}

	// Compact + slim (agent stdout / --compact)
	var buf bytes.Buffer
	if err := (&JSONWriter{Compact: true, Slim: true}).Write(&buf, report); err != nil {
		t.Fatalf("Write error: %v", err)
	}
	out := buf.String()
	if bytes.Count(buf.Bytes(), []byte("\n")) != 1 {
		t.Errorf("compact JSON should be single-line, got:\n%s", out)
	}
	if bytes.Contains(buf.Bytes(), []byte("Very long verbose message body")) {
		t.Errorf("slim JSON should omit discarded/suppressed/resolved message body, got:\n%s", out)
	}
	var parsed review.Report
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("Unmarshal slim JSON: %v", err)
	}
	if len(parsed.Discarded) != 1 || parsed.Discarded[0].Finding.ID != "id-1" || parsed.Discarded[0].Reason != "evidence not found" {
		t.Errorf("slim discarded lost identity: %+v", parsed.Discarded)
	}
	if len(parsed.Suppressed) != 1 || parsed.Suppressed[0].Finding.ID != "id-1" {
		t.Errorf("slim suppressed lost identity: %+v", parsed.Suppressed)
	}
	if parsed.Delta == nil || len(parsed.Delta.Resolved) != 1 || parsed.Delta.Resolved[0].ID != "id-1" {
		t.Errorf("slim resolved lost identity: %+v", parsed.Delta)
	}

	// Default JSONWriter (file export / library callers) preserves full payloads.
	var vbuf bytes.Buffer
	if err := (&JSONWriter{}).Write(&vbuf, report); err != nil {
		t.Fatalf("Default Write error: %v", err)
	}
	if !bytes.Contains(vbuf.Bytes(), []byte("Very long verbose message body")) {
		t.Error("default JSONWriter should preserve full finding payload")
	}
}
