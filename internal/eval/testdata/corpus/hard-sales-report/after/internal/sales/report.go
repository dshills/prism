package sales

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"time"
)

// Line is one product in the weekly report.
type Line struct {
	Rank         int
	SKU          string
	Units        int
	RevenueCents int64
	// Share is the product's percent of the week's revenue.
	Share  float64
	Change Change
}

// Report is the weekly sales email: the week's totals and its best
// sellers.
type Report struct {
	WeekStart    time.Time
	Orders       int
	RevenueCents int64
	Lines        []Line
}

// WeeklyReport reports on the week starting at weekStart, with each of the
// top n products compared with the week before.
func WeeklyReport(orders []Order, weekStart time.Time, n int) Report {
	cur, prev := splitWeeks(orders, weekStart)
	totals := Totals(cur)
	changes := weekOverWeek(totals, Totals(prev))

	rep := Report{WeekStart: weekStart}
	for _, o := range cur {
		if !o.Refunded {
			rep.Orders++
		}
	}
	for _, t := range totals {
		rep.RevenueCents += t.RevenueCents
	}

	ranked := rankByRevenue(totals)
	for i, t := range ranked[:min(max(n, 0), len(ranked))] {
		share := 0.0
		if rep.RevenueCents > 0 {
			share = float64(t.RevenueCents) / float64(rep.RevenueCents) * 100
		}
		rep.Lines = append(rep.Lines, Line{
			Rank:         i + 1,
			SKU:          t.SKU,
			Units:        t.Units,
			RevenueCents: t.RevenueCents,
			Share:        share,
			Change:       changes[i],
		})
	}
	return rep
}

// WriteCSV writes the report's lines as CSV, with a header row, for the
// spreadsheet attached to the email.
func WriteCSV(w io.Writer, rep Report) error {
	cw := csv.NewWriter(w)
	rows := [][]string{{"rank", "sku", "units", "revenue", "share", "vs last week"}}
	for _, l := range rep.Lines {
		rows = append(rows, []string{
			strconv.Itoa(l.Rank),
			l.SKU,
			strconv.Itoa(l.Units),
			dollars(l.RevenueCents),
			fmt.Sprintf("%.1f%%", l.Share),
			formatChange(l.Change),
		})
	}
	if err := cw.WriteAll(rows); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func dollars(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}

func formatChange(c Change) string {
	if c.New {
		return "new"
	}
	return fmt.Sprintf("%+.1f%%", c.Pct)
}
