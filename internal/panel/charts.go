package panel

import (
	"fmt"
	"html/template"
	"sort"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/runlog"
)

type dayToken struct {
	Day   time.Time
	Label string
	Total int
}

type statusShare struct {
	Status  string
	Count   int
	Percent int
}

type nodeDuration struct {
	Node       string
	AvgSeconds float64
	Count      int
	Percent    int
	Slowest    bool
}

func dailyTokens(runs []*runlog.Run, now time.Time, days int) []dayToken {
	if days <= 0 {
		days = 1
	}
	today := now.UTC().Truncate(24 * time.Hour)
	buckets := make([]dayToken, days)
	index := map[string]int{}
	for offset := 0; offset < days; offset++ {
		day := today.AddDate(0, 0, -(days - 1 - offset))
		buckets[offset] = dayToken{Day: day, Label: day.Format("01-02")}
		index[day.Format("2006-01-02")] = offset
	}
	cutoff := today.AddDate(0, 0, -(days - 1))
	for _, run := range runs {
		if !run.HasUsage || run.Usage.Total <= 0 {
			continue
		}
		if run.Started.Before(cutoff) {
			continue
		}
		slot, ok := index[run.Started.UTC().Truncate(24*time.Hour).Format("2006-01-02")]
		if !ok {
			continue
		}
		buckets[slot].Total += run.Usage.Total
	}
	return buckets
}

func statusShares(runs []*runlog.Run) []statusShare {
	order := []string{runlog.StatusDone, runlog.StatusFailed, runlog.StatusNeedsHuman, runlog.StatusInterrupted}
	counts := map[string]int{}
	total := 0
	for _, run := range runs {
		status := run.Status
		if status == runlog.StatusRunning {
			status = runlog.StatusInterrupted
		}
		counts[status]++
		total++
	}
	shares := make([]statusShare, 0, len(order))
	for _, status := range order {
		count := counts[status]
		if count == 0 {
			continue
		}
		shares = append(shares, statusShare{Status: status, Count: count, Percent: percentOf(count, total)})
	}
	return shares
}

func nodeDurations(runs []*runlog.Run, repo, profile string) []nodeDuration {
	type aggregate struct {
		total float64
		count int
	}
	sums := map[string]aggregate{}
	order := make([]string, 0)
	for _, run := range runs {
		if run.Repo != repo || run.Profile != profile {
			continue
		}
		for _, step := range run.Steps {
			if step.Duration <= 0 {
				continue
			}
			node := step.Node
			if node == "" {
				node = step.Path
			}
			current, ok := sums[node]
			if !ok {
				order = append(order, node)
			}
			current.total += step.Duration.Seconds()
			current.count++
			sums[node] = current
		}
	}
	if len(order) == 0 {
		return nil
	}
	rows := make([]nodeDuration, 0, len(order))
	maxAvg := 0.0
	for _, node := range order {
		avg := sums[node].total / float64(sums[node].count)
		if avg > maxAvg {
			maxAvg = avg
		}
		rows = append(rows, nodeDuration{Node: node, AvgSeconds: avg, Count: sums[node].count})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].AvgSeconds == rows[j].AvgSeconds {
			return rows[i].Node < rows[j].Node
		}
		return rows[i].AvgSeconds > rows[j].AvgSeconds
	})
	for i := range rows {
		rows[i].Percent = percentOfFloat(rows[i].AvgSeconds, maxAvg)
		if rows[i].AvgSeconds == maxAvg {
			rows[i].Slowest = true
		}
	}
	return rows
}

func percentOf(value, total int) int {
	if total <= 0 {
		return 0
	}
	return int(float64(value)/float64(total)*100 + 0.5)
}

func percentOfFloat(value, max float64) int {
	if max <= 0 {
		return 0
	}
	percent := int(value / max * 100)
	if percent < 2 && value > 0 {
		return 2
	}
	return percent
}

// tokenChartSVG draws one bar per day with a muted grid and the current day in
// the accent. It is the one data moment on the overview.
func tokenChartSVG(days []dayToken) template.HTML {
	const (
		width   = 760.0
		height  = 220.0
		left    = 46.0
		right   = 8.0
		top     = 18.0
		bottom  = 30.0
		plotTop = top
	)
	plotWidth := width - left - right
	plotHeight := height - top - bottom
	max := 0
	for _, day := range days {
		if day.Total > max {
			max = day.Total
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %.0f %.0f" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="每日 token">`, width, height)
	for line := 0; line <= 2; line++ {
		y := plotTop + plotHeight*float64(line)/2
		fmt.Fprintf(&b, `<line class="grid" x1="%.0f" y1="%.0f" x2="%.0f" y2="%.0f"/>`, left, y, width-right, y)
		value := max - max*line/2
		fmt.Fprintf(&b, `<text x="%.0f" y="%.0f" text-anchor="end">%s</text>`, left-8, y+3, shortTokens(value))
	}
	fmt.Fprintf(&b, `<line class="axis" x1="%.0f" y1="%.0f" x2="%.0f" y2="%.0f"/>`, left, plotTop+plotHeight, width-right, plotTop+plotHeight)
	if len(days) > 0 {
		step := plotWidth / float64(len(days))
		barWidth := step * 0.58
		labelEvery := 1
		if len(days) > 8 {
			labelEvery = 2
		}
		for i, day := range days {
			x := left + step*float64(i) + (step-barWidth)/2
			barHeight := 0.0
			if max > 0 && day.Total > 0 {
				barHeight = plotHeight * float64(day.Total) / float64(max)
			}
			class := "bar"
			if i == len(days)-1 {
				class += " today"
			}
			fmt.Fprintf(&b, `<rect class="%s" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2"><title>%s · %s token</title></rect>`,
				class, x, plotTop+plotHeight-barHeight, barWidth, barHeight, template.HTMLEscapeString(day.Label), shortTokens(day.Total))
			if (len(days)-1-i)%labelEvery == 0 {
				fmt.Fprintf(&b, `<text x="%.1f" y="%.0f" text-anchor="middle">%s</text>`, x+barWidth/2, height-10, template.HTMLEscapeString(day.Label))
			}
		}
		today := days[len(days)-1]
		if today.Total > 0 && max > 0 {
			barHeight := plotHeight * float64(today.Total) / float64(max)
			barTop := plotTop + plotHeight - barHeight
			y := barTop + 12
			if y > plotTop+plotHeight-4 {
				y = plotTop + plotHeight - 4
			}
			todayX := left + step*float64(len(days)-1) + (step-barWidth)/2
			labelX := todayX - 6
			anchor := "end"
			if labelX-left < 70 {
				labelX = todayX + barWidth + 6
				anchor = "start"
			}
			fmt.Fprintf(&b, `<text class="today-value" x="%.0f" y="%.0f" text-anchor="%s">%s</text>`, labelX, y, anchor, groupThousands(today.Total))
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func shortTokens(value int) string {
	switch {
	case value >= 1000000:
		return fmt.Sprintf("%.1fM", float64(value)/1000000)
	case value >= 1000:
		return fmt.Sprintf("%.0fk", float64(value)/1000)
	default:
		return fmt.Sprintf("%d", value)
	}
}

// groupThousands formats an integer with narrow spaces every three digits, the
// one number format the panel uses everywhere.
func groupThousands(value int) string {
	digits := fmt.Sprintf("%d", value)
	if len(digits) <= 3 {
		return digits
	}
	var parts []string
	for len(digits) > 3 {
		parts = append([]string{digits[len(digits)-3:]}, parts...)
		digits = digits[:len(digits)-3]
	}
	parts = append([]string{digits}, parts...)
	return strings.Join(parts, " ")
}
