package review

import (
	"encoding/json"
	"fmt"
	"strings"
)

// rawFinding is the JSON structure returned by the LLM and also used for
// cache storage. Provider/Model are set only on the cache-storage path so
// cached findings round-trip their provenance; LLM responses won't populate
// them (the model doesn't know its own identity) — the engine stamps those
// from the provider after parsing.
type rawFinding struct {
	Severity   string   `json:"severity"`
	Category   string   `json:"category"`
	Title      string   `json:"title"`
	Message    string   `json:"message"`
	Suggestion string   `json:"suggestion"`
	Confidence float64  `json:"confidence"`
	Path       string   `json:"path"`
	StartLine  int      `json:"startLine"`
	EndLine    int      `json:"endLine"`
	Tags       []string `json:"tags"`
	Evidence   string   `json:"evidence,omitempty"`
	Fix        *Fix     `json:"fix,omitempty"`
	Provider   string   `json:"provider,omitempty"`
	Model      string   `json:"model,omitempty"`
}

func parseFindings(content string) ([]Finding, error) {
	content = strings.TrimSpace(content)

	// Strip markdown code fences if present
	if strings.HasPrefix(content, "```") {
		lines := strings.Split(content, "\n")
		if len(lines) >= 2 {
			// Remove first line (```json) and last line (```)
			start := 1
			end := len(lines)
			if strings.TrimSpace(lines[end-1]) == "```" {
				end = end - 1
			}
			if start < end {
				content = strings.TrimSpace(strings.Join(lines[start:end], "\n"))
			} else {
				// Empty code fence (e.g., "```\n```") — treat as empty array
				content = "[]"
			}
		}
	}

	raw, err := decodeRawFindings(content)
	if err != nil {
		return nil, err
	}
	return rawToFindings(raw), nil
}

// rawToFindings converts decoded response findings to Findings with IDs.
func rawToFindings(raw []rawFinding) []Finding {
	findings := make([]Finding, 0, len(raw))
	for _, r := range raw {
		f := Finding{
			Severity:   normalizeSeverity(r.Severity),
			Category:   Category(strings.ToLower(strings.TrimSpace(r.Category))),
			Title:      r.Title,
			Message:    r.Message,
			Suggestion: r.Suggestion,
			Confidence: normalizeConfidence(r.Confidence),
			Tags:       r.Tags,
			Evidence:   r.Evidence,
			Fix:        usableFix(r.Fix),
			Provider:   r.Provider,
			Model:      r.Model,
			Locations: []Location{
				{
					Path: r.Path,
					Lines: LineRange{
						Start: r.StartLine,
						End:   r.EndLine,
					},
				},
			},
		}
		f.ID = generateFindingID(f)
		findings = append(findings, f)
	}
	return findings
}

// normalizeSeverity is the severity a model meant. Structured output holds it
// to the three prism has, but a model without it can answer "critical" or
// "info", which would otherwise rank below low: not gating the run, not
// counted in the summary, and not shown.
func normalizeSeverity(s string) Severity {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "high", "critical", "blocker", "severe", "major", "error", "fatal":
		return SeverityHigh
	case "low", "info", "informational", "minor", "note", "nit", "trivial", "suggestion":
		return SeverityLow
	default: // "medium", "moderate", "warning", or nothing recognisable
		return SeverityMedium
	}
}

// normalizeConfidence is a confidence between 0 and 1; a model may give a
// percentage.
func normalizeConfidence(c float64) float64 {
	if c > 1 {
		c /= 100
	}
	return min(max(c, 0), 1)
}

// decodeRawFindings reads a response's findings: a JSON array of them, or
// the {"findings": [...]} object that structured output returns.
func decodeRawFindings(content string) ([]rawFinding, error) {
	if strings.HasPrefix(content, "{") {
		var wrapped struct {
			Findings *[]rawFinding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(content), &wrapped); err != nil {
			return nil, fmt.Errorf("invalid findings object: %w", err)
		}
		if wrapped.Findings == nil {
			return nil, fmt.Errorf(`invalid findings object: no "findings" array`)
		}
		return *wrapped.Findings, nil
	}
	if content == "null" {
		return nil, fmt.Errorf("invalid JSON array: got null")
	}
	var raw []rawFinding
	if err := json.Unmarshal([]byte(content), &raw); err != nil {
		return nil, fmt.Errorf("invalid JSON array: %w", err)
	}
	return raw, nil
}

// usableFix is the fix a response gave, or nil when it gave none: the schema
// requires the field, so "no fix" arrives as empty strings. A fix that
// changes nothing is no fix either.
func usableFix(f *Fix) *Fix {
	if f == nil || strings.TrimSpace(f.Before) == "" || f.Before == f.After {
		return nil
	}
	return &Fix{Before: f.Before, After: f.After}
}

// stampProvenance sets Provider and Model on every finding that doesn't
// already have them. Used after parsing fresh LLM responses; cached findings
// retain whatever the cache wrote.
func stampProvenance(findings []Finding, provider, model string) []Finding {
	for i := range findings {
		if findings[i].Provider == "" {
			findings[i].Provider = provider
		}
		if findings[i].Model == "" {
			findings[i].Model = model
		}
	}
	return findings
}

// findingsToRaw converts parsed Findings back to rawFinding format for cache storage.
func findingsToRaw(findings []Finding) []rawFinding {
	raw := make([]rawFinding, len(findings))
	for i, f := range findings {
		r := rawFinding{
			Severity:   string(f.Severity),
			Category:   string(f.Category),
			Title:      f.Title,
			Message:    f.Message,
			Suggestion: f.Suggestion,
			Confidence: f.Confidence,
			Tags:       f.Tags,
			Evidence:   f.Evidence,
			Fix:        f.Fix,
			Provider:   f.Provider,
			Model:      f.Model,
		}
		if len(f.Locations) > 0 {
			r.Path = f.Locations[0].Path
			r.StartLine = f.Locations[0].Lines.Start
			r.EndLine = f.Locations[0].Lines.End
		}
		raw[i] = r
	}
	return raw
}
