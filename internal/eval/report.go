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

// tiers are the tiers the evaluated cases span, easiest first.
func (r *Report) tiers() []string {
	var out []string
	for _, t := range Tiers {
		if slices.ContainsFunc(r.Cases, func(c Case) bool { return c.TierName() == t && !c.Control() }) {
			out = append(out, t)
		}
	}
	return out
}

// rows are the summaries' cells, shared by the text and markdown tables. A
// column per tier is shown when the cases span more than one.
func (r *Report) rows() (header []string, rows [][]string) {
	tiers := r.tiers()
	if len(tiers) < 2 {
		tiers = nil
	}
	header = []string{"Model", "F1", "Caught", "Recall"}
	for _, t := range tiers {
		header = append(header, strings.ToUpper(t[:1])+t[1:])
	}
	header = append(header, "Precision", "Caught ≥ medium", "Control FPs", "Failed",
		"Median time", "Slowest", "Output tokens (reasoning)", "Cost", "Cost per bug")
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
		row := []string{
			s.String(),
			fmt.Sprintf("%.2f", s.F1),
			fmt.Sprintf("%d/%d", s.Caught, s.Expected),
			fmt.Sprintf("%.0f%%", 100*s.Recall),
		}
		for _, t := range tiers {
			ts := s.Tiers[t]
			row = append(row, fmt.Sprintf("%d/%d", ts.Caught, ts.Expected))
		}
		precision := "—"
		if s.BuggyFindings > 0 {
			precision = fmt.Sprintf("%.0f%%", 100*s.Precision)
		}
		rows = append(rows, append(row,
			precision,
			strconv.Itoa(s.CaughtBlocking),
			fps,
			fmt.Sprintf("%d/%d", s.Failed, s.Reviews),
			seconds(s.MedianMs),
			seconds(s.MaxMs),
			fmt.Sprintf("%d (%d)", s.OutputTokens, s.ReasoningTokens),
			cost,
			perBug,
		))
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
	out = append(out, fmt.Sprintf("Best overall: %s (F1 %.2f: %.0f%% of bugs caught, %.0f%% precision, %s)",
		best, best.F1, 100*best.Recall, 100*best.Precision, costText(best.CostUSD)))
	most := slices.MaxFunc(r.Summaries, func(a, b Summary) int { return cmp.Compare(a.Recall, b.Recall) })
	if most.Recall > best.Recall {
		out = append(out, fmt.Sprintf("Most bugs caught: %s (%.0f%%, precision %.0f%%)", most, 100*most.Recall, 100*most.Precision))
	}
	// Within 0.10 of the best F1 and without failures: the fastest and the
	// cheapest of those are the practical choices.
	near := slices.DeleteFunc(slices.Clone(r.Summaries), func(s Summary) bool {
		return s.F1 < best.F1-0.10 || s.Failed > 0
	})
	if len(near) > 1 {
		fast := slices.MinFunc(near, func(a, b Summary) int { return cmp.Compare(a.MedianMs, b.MedianMs) })
		out = append(out, fmt.Sprintf("Fastest within 0.10 F1 of that: %s (median %s, F1 %.2f)", fast, seconds(fast.MedianMs), fast.F1))
		cheap := slices.MinFunc(near, func(a, b Summary) int { return compareCost(a.CostUSD, b.CostUSD) })
		if cheap.CostUSD != nil {
			out = append(out, fmt.Sprintf("Cheapest within 0.10 F1 of that: %s (%s, F1 %.2f)", cheap, costText(cheap.CostUSD), cheap.F1))
		}
	}
	return out
}

// checkers say, for each model whose findings were checked, what the check
// changed.
func (r *Report) checkers() []string {
	var out []string
	for _, s := range r.Summaries {
		if u := s.Unchecked; u != nil {
			out = append(out, fmt.Sprintf("%s: the checker refuted %d finding(s); bugs caught %d → %d, precision %.0f%% → %.0f%%, F1 %.2f → %.2f, control FPs %d → %d",
				s, u.Refuted, u.Caught, s.Caught, 100*u.Precision, 100*s.Precision, u.F1, s.F1, u.FalsePositives, s.FalsePositives))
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
			rows = append(rows, []string{b.ID, c.TierName(), fmt.Sprintf("%d/%d", caught, total), strings.Join(missedBy, ", ")})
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
	without := ""
	if !r.RelatedCode {
		without = ", without related code"
	}
	return fmt.Sprintf("%d cases, %d seeded bugs, %d run(s) of each%s, %s.",
		len(r.Cases), r.Bugs(), r.Runs, without, r.GeneratedAt.Local().Format("2006-01-02 15:04"))
}

const notes = "Models are ranked by F1, which combines bugs caught (recall) with precision. " +
	"Caught counts a bug when a finding near its line names it. Precision is seeded bugs caught per finding on buggy cases; " +
	"the other findings may include real issues, but a model that flags everything, or one bug many times, scores low. " +
	"Control FPs are medium or high findings on correct changes. " +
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
	if checkers := r.checkers(); len(checkers) > 0 {
		p.f("\nWithout and with the checker, over the same reviews:\n")
		for _, line := range checkers {
			p.f("  %s\n", line)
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
		if row[3] != "" {
			missed = "missed by " + row[3]
		}
		t.f("  %s\t%s\t%s\t%s\n", row[0], row[1], row[2], missed)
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
	if checkers := r.checkers(); len(checkers) > 0 {
		p.f("\n## Without and with the checker\n\nOver the same reviews:\n\n")
		for _, line := range checkers {
			p.f("- %s\n", line)
		}
	}
	p.f("\n## By bug\n\n| Bug | Tier | Caught | Missed by |\n|---|---|---|---|\n")
	for _, row := range r.byBug() {
		p.f("| `%s` | %s | %s | %s |\n", row[0], row[1], row[2], row[3])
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
