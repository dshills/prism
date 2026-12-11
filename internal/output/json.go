package output

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/dshills/prism/internal/review"
)

// JSONWriter outputs the report as JSON. When Slim is true (enabled
// automatically for non-TTY stdout or --compact unless --verbose is set),
// findings inside Discarded, Suppressed, and Delta.Resolved are slimmed to
// compact summaries (ID, severity, category, title, primary location) to save
// agent context tokens. Direct callers and file exports preserve full findings
// by default.
type JSONWriter struct {
	Compact bool
	Slim    bool
}

func (j *JSONWriter) Write(w io.Writer, report *review.Report) error {
	out := report
	if report != nil && j.Slim {
		out = slimReport(report)
	}
	var (
		data []byte
		err  error
	)
	if j.Compact {
		data, err = json.Marshal(out)
	} else {
		data, err = json.MarshalIndent(out, "", "  ")
	}
	if err != nil {
		return fmt.Errorf("marshaling JSON: %w", err)
	}
	_, err = w.Write(data)
	if err != nil {
		return fmt.Errorf("writing JSON: %w", err)
	}
	_, err = fmt.Fprintln(w)
	return err
}

func slimReport(r *review.Report) *review.Report {
	cp := *r
	if len(r.Discarded) > 0 {
		cp.Discarded = make([]review.Discard, len(r.Discarded))
		for i, d := range r.Discarded {
			cp.Discarded[i] = review.Discard{
				Finding: slimFinding(d.Finding),
				Reason:  d.Reason,
			}
		}
	}
	if len(r.Suppressed) > 0 {
		cp.Suppressed = make([]review.Suppression, len(r.Suppressed))
		for i, s := range r.Suppressed {
			cp.Suppressed[i] = review.Suppression{
				Finding: slimFinding(s.Finding),
				Source:  s.Source,
				Reason:  s.Reason,
			}
		}
	}
	if r.Delta != nil && len(r.Delta.Resolved) > 0 {
		dcp := *r.Delta
		dcp.Resolved = make([]review.Finding, len(r.Delta.Resolved))
		for i, f := range r.Delta.Resolved {
			dcp.Resolved[i] = slimFinding(f)
		}
		cp.Delta = &dcp
	}
	return &cp
}

func slimFinding(f review.Finding) review.Finding {
	var locs []review.Location
	if len(f.Locations) > 0 {
		locs = []review.Location{{
			Path:   f.Locations[0].Path,
			Lines:  f.Locations[0].Lines,
			Commit: f.Locations[0].Commit,
		}}
	}
	return review.Finding{
		ID:        f.ID,
		Severity:  f.Severity,
		Category:  f.Category,
		Title:     f.Title,
		Locations: locs,
	}
}
