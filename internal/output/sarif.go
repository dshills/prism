package output

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/url"

	"github.com/dshills/prism/internal/review"
)

// SARIFWriter outputs findings in SARIF v2.1.0 format.
type SARIFWriter struct {
	Compact bool
}

func (s *SARIFWriter) Write(w io.Writer, report *review.Report) error {
	sarif := buildSARIF(report)
	var (
		data []byte
		err  error
	)
	if s.Compact {
		data, err = json.Marshal(sarif)
	} else {
		data, err = json.MarshalIndent(sarif, "", "  ")
	}
	if err != nil {
		return fmt.Errorf("marshaling SARIF: %w", err)
	}
	_, err = w.Write(data)
	if err != nil {
		return fmt.Errorf("writing SARIF: %w", err)
	}
	_, err = fmt.Fprintln(w)
	return err
}

// SARIF schema types (v2.1.0)

type sarifLog struct {
	Version string     `json:"version"`
	Schema  string     `json:"$schema"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
	// Properties carries prism's coverage record, so a SARIF consumer can
	// tell a clean run from a partial one (FR-1).
	Properties *sarifRunProperties `json:"properties,omitempty"`
}

type sarifRunProperties struct {
	Coverage review.Coverage `json:"coverage"`
	// Delta records a comparison with an earlier review (--since), so a
	// log written with --only-new is not later taken for a full review.
	Delta *review.DeltaSummary `json:"delta,omitempty"`
}

type sarifTool struct {
	Driver     sarifDriver          `json:"driver"`
	Extensions []sarifToolComponent `json:"extensions,omitempty"`
}

type sarifDriver struct {
	Name           string                 `json:"name"`
	Version        string                 `json:"version"`
	InformationURI string                 `json:"informationUri"`
	Rules          []sarifRule            `json:"rules"`
	Properties     *sarifDriverProperties `json:"properties,omitempty"`
}

// sarifToolComponent represents a non-driver tool component, used here to
// record each LLM that produced findings. GitHub code scanning and other
// SARIF consumers expose extensions as part of the tool identity.
type sarifToolComponent struct {
	Name           string                    `json:"name"`
	Organization   string                    `json:"organization,omitempty"`
	Version        string                    `json:"version,omitempty"`
	InformationURI string                    `json:"informationUri,omitempty"`
	Properties     *sarifExtensionProperties `json:"properties,omitempty"`
}

type sarifDriverProperties struct {
	Provenance []review.Provenance `json:"_provenance"`
}

type sarifExtensionProperties struct {
	AIGenerated bool   `json:"ai_generated"`
	Provider    string `json:"provider"`
	Model       string `json:"model"`
}

type sarifRule struct {
	ID               string               `json:"id"`
	Name             string               `json:"name"`
	ShortDescription sarifMessage         `json:"shortDescription"`
	DefaultConfig    sarifDefaultConfig   `json:"defaultConfiguration"`
	Properties       *sarifRuleProperties `json:"properties,omitempty"`
}

type sarifDefaultConfig struct {
	Level string `json:"level"`
}

type sarifRuleProperties struct {
	Tags []string `json:"tags,omitempty"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"`
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations,omitempty"`
	// PartialFingerprints carries the finding's stable ID, so GitHub code
	// scanning and other consumers track the same issue across runs even
	// when its lines move.
	PartialFingerprints map[string]string `json:"partialFingerprints,omitempty"`
	// BaselineState is "new" or "unchanged" when the review was compared
	// with an earlier one (--since).
	BaselineState string `json:"baselineState,omitempty"`
	// Suppressions marks a finding accepted by the baseline (external) or an
	// inline prism:ignore (inSource). Code scanning shows it as dismissed.
	Suppressions []sarifSuppression     `json:"suppressions,omitempty"`
	Properties   *sarifResultProperties `json:"properties,omitempty"`
}

type sarifSuppression struct {
	Kind          string `json:"kind"`
	Justification string `json:"justification,omitempty"`
}

// sarifEntry is a finding to emit, with its suppression when it has one.
type sarifEntry struct {
	finding    review.Finding
	suppressed *review.Suppression
}

func sarifEntries(report *review.Report) []sarifEntry {
	out := make([]sarifEntry, 0, len(report.Findings)+len(report.Suppressed))
	for _, f := range report.Findings {
		out = append(out, sarifEntry{finding: f})
	}
	for i := range report.Suppressed {
		out = append(out, sarifEntry{finding: report.Suppressed[i].Finding, suppressed: &report.Suppressed[i]})
	}
	return out
}

func sarifSuppressionFor(s *review.Suppression) sarifSuppression {
	kind := "external"
	if s.Source == review.SuppressedInline {
		kind = "inSource"
	}
	return sarifSuppression{Kind: kind, Justification: s.Reason}
}

// sarifFingerprintKey names prism's finding ID among a result's partial
// fingerprints; the reader of earlier reviews (--since) uses the same key.
const sarifFingerprintKey = review.SARIFFingerprintKey

// sarifResultProperties carries per-finding provenance. Consumers link a
// result to its producing extension by matching (provider, model) against
// tool.extensions[].name — no custom index is emitted, keeping the shape
// compatible with standard SARIF ingest.
type sarifResultProperties struct {
	AIGenerated bool                `json:"ai_generated,omitempty"`
	Provider    string              `json:"provider,omitempty"`
	Model       string              `json:"model,omitempty"`
	Suggestion  string              `json:"suggestion,omitempty"`
	Fix         *review.Fix         `json:"fix,omitempty"`
	Calibration *review.Calibration `json:"calibration,omitempty"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           *sarifRegion          `json:"region,omitempty"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
	EndLine   int `json:"endLine,omitempty"`
}

func sarifRegionFor(lines review.LineRange) *sarifRegion {
	if lines.Start < 1 {
		return nil
	}
	end := lines.End
	if end < lines.Start {
		end = lines.Start
	}
	return &sarifRegion{
		StartLine: lines.Start,
		EndLine:   end,
	}
}

func buildSARIF(report *review.Report) sarifLog {
	rulesMap := make(map[string]bool)
	rules := make([]sarifRule, 0)
	entries := sarifEntries(report)
	results := make([]sarifResult, 0, len(entries))

	for _, e := range entries {
		f := e.finding
		ruleID := generateRuleID(f)

		// Register rule in stable order on first sight.
		if !rulesMap[ruleID] {
			rulesMap[ruleID] = true
			rule := sarifRule{
				ID:               ruleID,
				Name:             string(f.Category),
				ShortDescription: sarifMessage{Text: f.Title},
				DefaultConfig:    sarifDefaultConfig{Level: severityToLevel(f.Severity)},
			}
			if len(f.Tags) > 0 {
				rule.Properties = &sarifRuleProperties{Tags: f.Tags}
			}
			rules = append(rules, rule)
		}

		result := sarifResult{
			RuleID:  ruleID,
			Level:   severityToLevel(f.Severity),
			Message: sarifMessage{Text: cmp.Or(f.Message, f.Title)}, // must not be empty
		}
		if f.ID != "" {
			result.PartialFingerprints = map[string]string{sarifFingerprintKey: f.ID}
		}
		switch f.Delta {
		case review.DeltaNew:
			result.BaselineState = "new"
		case review.DeltaPersisting:
			result.BaselineState = "unchanged"
		}

		for _, loc := range f.Locations {
			result.Locations = append(result.Locations, sarifLocation{
				PhysicalLocation: sarifPhysicalLocation{
					ArtifactLocation: sarifArtifactLocation{URI: (&url.URL{Path: loc.Path}).EscapedPath()},
					Region:           sarifRegionFor(loc.Lines),
				},
			})
		}

		if f.Provider != "" || f.Model != "" || f.Suggestion != "" || f.Fix != nil || f.Calibration != nil {
			props := &sarifResultProperties{
				Provider:    f.Provider,
				Model:       f.Model,
				Suggestion:  f.Suggestion,
				Fix:         f.Fix,
				Calibration: f.Calibration,
			}
			if f.Provider != "" || f.Model != "" {
				props.AIGenerated = true
			}
			result.Properties = props
		}

		if e.suppressed != nil {
			result.Suppressions = []sarifSuppression{sarifSuppressionFor(e.suppressed)}
		}

		results = append(results, result)
	}

	driver := sarifDriver{
		Name:           "prism",
		Version:        report.Version,
		InformationURI: "https://github.com/dshills/prism",
		Rules:          rules,
	}
	if len(report.Provenance) > 0 {
		driver.Properties = &sarifDriverProperties{Provenance: report.Provenance}
	}

	tool := sarifTool{Driver: driver}
	tool.Extensions = buildExtensions(report.Provenance, report.Findings)

	return sarifLog{
		Version: "2.1.0",
		Schema:  "https://raw.githubusercontent.com/oasis-tcs/sarif-spec/main/sarif-2.1/schema/sarif-schema-2.1.0.json",
		Runs: []sarifRun{
			{
				Tool:       tool,
				Results:    results,
				Properties: &sarifRunProperties{Coverage: report.Coverage, Delta: report.Delta},
			},
		},
	}
}

// buildExtensions emits one tool component per unique (provider, model),
// preferring the order of report.Provenance (which enumerates every reviewer
// — even zero-finding ones in compare mode) and falling back to order of
// appearance in findings. Consumers link results to extensions by matching
// result.properties.{provider, model} against tool.extensions[].name.
func buildExtensions(provenance []review.Provenance, findings []review.Finding) []sarifToolComponent {
	seen := make(map[string]bool)
	var exts []sarifToolComponent
	add := func(provider, model string) {
		if provider == "" && model == "" {
			return
		}
		key := provider + "\x00" + model
		if seen[key] {
			return
		}
		seen[key] = true
		exts = append(exts, sarifToolComponent{
			Name:         provider + "/" + model,
			Organization: provider,
			Version:      model,
			Properties: &sarifExtensionProperties{
				AIGenerated: true,
				Provider:    provider,
				Model:       model,
			},
		})
	}
	for _, p := range provenance {
		add(p.Provider, p.Model)
	}
	for _, f := range findings {
		add(f.Provider, f.Model)
	}
	return exts
}

// severityToLevel maps prism severity to SARIF level.
func severityToLevel(s review.Severity) string {
	switch s {
	case review.SeverityHigh:
		return "error"
	case review.SeverityMedium:
		return "warning"
	case review.SeverityLow:
		return "note"
	default:
		return "note"
	}
}

// generateRuleID creates a stable rule ID from category + title.
func generateRuleID(f review.Finding) string {
	data := fmt.Sprintf("%s/%s", f.Category, f.Title)
	h := sha256.Sum256([]byte(data))
	return fmt.Sprintf("prism/%s/%x", f.Category, h[:4])
}
