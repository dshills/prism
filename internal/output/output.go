package output

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/dshills/prism/internal/review"
)

// Options tunes output formatting for agents and terminals.
type Options struct {
	// Compact emits single-line JSON without indentation (lossless). When
	// writing JSON to non-TTY stdout via WriteReportWithOptions, compact
	// whitespace is enabled automatically unless Verbose is set.
	Compact bool
	// Slim omits verbose fields (message, suggestion, evidence, fix, tags)
	// inside discarded, suppressed, and delta.resolved JSON arrays to save
	// agent context tokens. Ignored when Verbose is set.
	Slim bool
	// Verbose preserves indented JSON and full Finding payloads even when
	// stdout is not a TTY or Slim is set.
	Verbose bool
}

// Writer writes a report in a specific format.
type Writer interface {
	Write(w io.Writer, report *review.Report) error
}

// GetWriter returns a writer for the specified format with default options.
func GetWriter(format string) (Writer, error) {
	return GetWriterWithOptions(format, Options{})
}

// GetWriterWithOptions returns a writer for the specified format configured
// with opts.
func GetWriterWithOptions(format string, opts Options) (Writer, error) {
	switch format {
	case "text":
		return &TextWriter{}, nil
	case "json":
		return &JSONWriter{Compact: opts.Compact && !opts.Verbose, Slim: opts.Slim && !opts.Verbose}, nil
	case "markdown", "md":
		return &MarkdownWriter{}, nil
	case "sarif":
		return &SARIFWriter{Compact: opts.Compact && !opts.Verbose}, nil
	default:
		return nil, fmt.Errorf("unsupported output format: %s", format)
	}
}

// WriteReport writes the report to the specified output (file path or stdout).
func WriteReport(report *review.Report, format, outPath string) error {
	return WriteReportWithOptions(report, format, outPath, Options{})
}

// WriteReportWithOptions writes the report to outPath (or stdout) with opts.
// When writing JSON to non-TTY stdout (e.g., piped to an AI coding agent),
// compact output is enabled automatically unless Verbose is set.
func WriteReportWithOptions(report *review.Report, format, outPath string, opts Options) (err error) {
	if outPath == "" && format == "json" && !opts.Compact && !opts.Verbose && !isTerminal(os.Stdout) {
		opts.Compact = true
	}

	var writer Writer
	writer, err = GetWriterWithOptions(format, opts)
	if err != nil {
		return
	}

	var w io.Writer
	if outPath != "" {
		var f *os.File
		f, err = os.Create(outPath)
		if err != nil {
			return fmt.Errorf("creating output file: %w", err)
		}
		defer func() {
			if cerr := f.Close(); cerr != nil && err == nil {
				err = fmt.Errorf("closing output file: %w", cerr)
			}
		}()
		w = f
	} else {
		w = os.Stdout
	}

	err = writer.Write(w, report)
	return
}

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func groupBySeverity(findings []review.Finding) map[review.Severity][]review.Finding {
	m := make(map[review.Severity][]review.Finding)
	for _, f := range findings {
		m[f.Severity] = append(m[f.Severity], f)
	}
	return m
}

func primaryLocation(f review.Finding) review.Location {
	if len(f.Locations) > 0 {
		return f.Locations[0]
	}
	return review.Location{Path: "unknown"}
}

// provenanceLabel formats deduplicated provenance entries into a
// comma-separated string of provider/model pairs.
func provenanceLabel(provenance []review.Provenance) string {
	parts := make([]string, 0, len(provenance))
	for _, p := range provenance {
		switch {
		case p.Provider != "" && p.Model != "":
			parts = append(parts, p.Provider+"/"+p.Model)
		case p.Model != "":
			parts = append(parts, p.Model)
		case p.Provider != "":
			parts = append(parts, p.Provider)
		}
	}
	return strings.Join(parts, ", ")
}
