package eval

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

// WriteJSON writes the report as indented JSON.
func (r *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// row is one summary's cells, shared by the text and markdown tables.
func (r *Report) rows() (header []string, rows [][]string) {
	header = []string{"Model", "Caught", "Recall", "Caught ≥ medium", "Other findings", "Control FPs", "Failed",
		"Median time", "Slowest", "Output tokens (reasoning)", "Cost", "Cost per bug"}
	for _, s := range r.Summaries {
		cost, perBug := "—", "—"
		if s.CostUSD != nil {
			cost = fmt.Sprintf("$%.4f", *s.CostUSD)
			if s.Caught > 0 {
				perBug = fmt.Sprintf("$%.4f", *s.CostUSD/float64(s.Caught))
			}
		}
		fps := "—"
		if s.Controls > 0 {
			fps = strconv.Itoa(s.FalsePositives)
		}
		rows = append(rows, []string{
			s.String(),
			fmt.Sprintf("%d/%d", s.Caught, s.Expected),
			fmt.Sprintf("%.0f%%", 100*s.Recall),
			strconv.Itoa(s.CaughtBlocking),
			strconv.Itoa(s.Extra),
			fps,
			fmt.Sprintf("%d/%d", s.Failed, s.Reviews),
			seconds(s.MedianMs),
			seconds(s.MaxMs),
			fmt.Sprintf("%d (%d)", s.OutputTokens, s.ReasoningTokens),
			cost,
			perBug,
		})
	}
	return header, rows
}

func seconds(ms int64) string { return fmt.Sprintf("%.1fs", float64(ms)/1000) }

// picks are the one-line recommendations under the table.
func (r *Report) picks() []string {
	if len(r.Summaries) == 0 {
		return nil
	}
	best := r.Summaries[0]
	var out []string
	out = append(out, fmt.Sprintf("Most bugs caught: %s (%.0f%%, %s)", best, 100*best.Recall, costText(best.CostUSD)))
	// Within 10 points of the best recall and without failures: the
	// fastest and the cheapest of those are the practical choices.
	near := slices.DeleteFunc(slices.Clone(r.Summaries), func(s Summary) bool {
		return s.Recall < best.Recall-0.10 || s.Failed > 0
	})
	if len(near) > 1 {
		fast := slices.MinFunc(near, func(a, b Summary) int { return cmp.Compare(a.MedianMs, b.MedianMs) })
		out = append(out, fmt.Sprintf("Fastest within 10 points of that: %s (median %s, %.0f%%)", fast, seconds(fast.MedianMs), 100*fast.Recall))
		cheap := slices.MinFunc(near, func(a, b Summary) int { return compareCost(a.CostUSD, b.CostUSD) })
		if cheap.CostUSD != nil {
			out = append(out, fmt.Sprintf("Cheapest within 10 points of that: %s (%s, %.0f%%)", cheap, costText(cheap.CostUSD), 100*cheap.Recall))
		}
	}
	return out
}

func costText(c *float64) string {
	if c == nil {
		return "cost unknown"
	}
	return fmt.Sprintf("$%.4f", *c)
}

// byBug is each bug's catches over every model and run, and who missed it.
func (r *Report) byBug() [][]string {
	var rows [][]string
	for _, c := range r.Cases {
		for _, b := range c.Bugs {
			caught, total := 0, 0
			var missedBy []string
			for _, s := range r.Summaries {
				n := s.Missed[b.ID]
				total += r.Runs
				caught += r.Runs - n
				if n > 0 {
					label := s.String()
					if r.Runs > 1 {
						label += " ×" + strconv.Itoa(n)
					}
					missedBy = append(missedBy, label)
				}
			}
			rows = append(rows, []string{b.ID, fmt.Sprintf("%d/%d", caught, total), strings.Join(missedBy, ", ")})
		}
	}
	return rows
}

// failures lists the reviews that errored or did not cover their case.
func (r *Report) failures() []string {
	var out []string
	for _, res := range r.Results {
		if !res.Failed() {
			continue
		}
		reason := res.Error
		if reason == "" {
			var parts []string
			for _, s := range res.Skipped {
				parts = append(parts, s.Target+": "+s.Reason)
			}
			reason = "incomplete: " + strings.Join(parts, "; ")
		}
		out = append(out, fmt.Sprintf("%s, %s run %d: %s", res.Spec, res.Case, res.Run, reason))
	}
	return out
}

func (r *Report) intro() string {
	return fmt.Sprintf("%d cases, %d seeded bugs, %d run(s) of each, %s.",
		len(r.Cases), r.Bugs(), r.Runs, r.GeneratedAt.Local().Format("2006-01-02 15:04"))
}

const notes = "Caught counts a bug when a finding near its line names it. Other findings caught no seeded bug: " +
	"on buggy cases some may be real issues. Control FPs are medium or high findings on correct changes. " +
	"A failed review counts its case's bugs as missed. Times are wall time per review, with others in flight alongside."

// printer writes formatted text, keeping the first error.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) f(format string, a ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format, a...)
	}
}

// WriteText writes the report as aligned plain-text tables.
func (r *Report) WriteText(w io.Writer) error {
	p := &printer{w: w}
	p.f("Prism model evaluation: %s\n\n", r.intro())
	header, rows := r.rows()
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	t := &printer{w: tw}
	t.f("%s\n", strings.Join(header, "\t"))
	for _, row := range rows {
		t.f("%s\n", strings.Join(row, "\t"))
	}
	if t.err != nil {
		return t.err
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if picks := r.picks(); len(picks) > 0 {
		p.f("\n")
		for _, line := range picks {
			p.f("%s\n", line)
		}
	}
	p.f("\nBy bug:\n")
	if p.err != nil {
		return p.err
	}
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	t = &printer{w: tw}
	for _, row := range r.byBug() {
		missed := ""
		if row[2] != "" {
			missed = "missed by " + row[2]
		}
		t.f("  %s\t%s\t%s\n", row[0], row[1], missed)
	}
	if t.err != nil {
		return t.err
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if f := r.failures(); len(f) > 0 {
		p.f("\nFailed or incomplete reviews:\n")
		for _, line := range f {
			p.f("  %s\n", line)
		}
	}
	p.f("\n%s\n", notes)
	return p.err
}

// WriteMarkdown writes the report as Markdown tables.
func (r *Report) WriteMarkdown(w io.Writer) error {
	p := &printer{w: w}
	p.f("# Prism model evaluation\n\n%s\n\n", r.intro())
	header, rows := r.rows()
	p.f("| %s |\n|%s\n", strings.Join(header, " | "), strings.Repeat("---|", len(header)))
	for _, row := range rows {
		p.f("| %s |\n", strings.Join(row, " | "))
	}
	if picks := r.picks(); len(picks) > 0 {
		p.f("\n## Picks\n\n")
		for _, line := range picks {
			label, rest, _ := strings.Cut(line, ": ")
			p.f("- **%s:** %s\n", label, rest)
		}
	}
	p.f("\n## By bug\n\n| Bug | Caught | Missed by |\n|---|---|---|\n")
	for _, row := range r.byBug() {
		p.f("| `%s` | %s | %s |\n", row[0], row[1], row[2])
	}
	if f := r.failures(); len(f) > 0 {
		p.f("\n## Failed or incomplete reviews\n\n")
		for _, line := range f {
			p.f("- %s\n", line)
		}
	}
	p.f("\n%s\n", notes)
	return p.err
}
