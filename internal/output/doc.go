// Package output formats review reports for display or machine consumption.
//
// Four formats are supported:
//   - text     — streamlined terminal output with calibration and timing summaries (default)
//   - json     — structured JSON report (supports Compact single-line output,
//     auto-enabled for non-TTY stdout, and Slim summaries for discarded,
//     suppressed, and resolved entries)
//   - markdown — PR-comment-friendly with collapsible sections per finding
//   - sarif    — SARIF v2.1.0 for upload to GitHub Advanced Security and other
//     CI tools (supports Compact output and stores suggestion, fix, and
//     calibration metadata in result.properties)
//
// Use [GetWriter] or [GetWriterWithOptions] to obtain a [Writer] for a given
// format string, then call [Writer.Write] with an [io.Writer] and a
// [*review.Report]. [WriteReportWithOptions], [WriteToFile], and
// [WriteToStdout] handle destination selection.
package output
