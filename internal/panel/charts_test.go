package panel

import (
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/runlog"
)

func runAt(started time.Time, total int, status string, steps ...runlog.Step) *runlog.Run {
	run := &runlog.Run{Started: started, Status: status, Steps: steps}
	if total > 0 {
		run.HasUsage = true
		run.Usage = runlog.Usage{Total: total}
	}
	return run
}

func TestDailyTokensBucketByUTCDay(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	runs := []*runlog.Run{
		runAt(time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC), 120, runlog.StatusDone),
		runAt(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC), 80, runlog.StatusFailed),
		runAt(time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC), 50, runlog.StatusDone),
		runAt(time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), 999, runlog.StatusDone),
		runAt(time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC), 0, runlog.StatusDone),
	}
	days := dailyTokens(runs, now, 14)
	if len(days) != 14 {
		t.Fatalf("days = %d, want 14", len(days))
	}
	if got := days[len(days)-1]; got.Total != 200 || got.Label != "11-30" {
		t.Fatalf("today bucket = %+v", got)
	}
	if got := days[len(days)-2]; got.Total != 50 {
		t.Fatalf("yesterday bucket = %+v", got)
	}
	total := 0
	for _, day := range days {
		total += day.Total
	}
	if total != 250 {
		t.Fatalf("window total = %d, want 250 (runs outside the window and without usage excluded)", total)
	}
}

func TestStatusSharesSkipEmptyStatuses(t *testing.T) {
	runs := []*runlog.Run{
		{Status: runlog.StatusDone}, {Status: runlog.StatusDone},
		{Status: runlog.StatusFailed}, {Status: runlog.StatusInterrupted},
	}
	shares := statusShares(runs)
	if len(shares) != 3 {
		t.Fatalf("shares = %+v", shares)
	}
	if shares[0].Status != runlog.StatusDone || shares[0].Count != 2 || shares[0].Percent != 50 {
		t.Fatalf("done share = %+v", shares[0])
	}
	if shares[2].Status != runlog.StatusInterrupted || shares[2].Percent != 25 {
		t.Fatalf("interrupted share = %+v", shares[2])
	}
}

func TestNodeDurationsAverageAndRank(t *testing.T) {
	step := func(node string, seconds float64) runlog.Step {
		return runlog.Step{Node: node, Duration: time.Duration(seconds * float64(time.Second))}
	}
	runs := []*runlog.Run{
		{Repo: "acme/widget", Profile: "general", Steps: []runlog.Step{step("implement", 10), step("gate", 30)}},
		{Repo: "acme/widget", Profile: "general", Steps: []runlog.Step{step("implement", 20)}},
		{Repo: "acme/other", Profile: "general", Steps: []runlog.Step{step("implement", 900)}},
	}
	rows := nodeDurations(runs, "acme/widget", "general")
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Node != "gate" || rows[0].AvgSeconds != 30 || rows[0].Count != 1 || !rows[0].Slowest {
		t.Fatalf("first row = %+v", rows[0])
	}
	if rows[1].Node != "implement" || rows[1].AvgSeconds != 15 || rows[1].Count != 2 || rows[1].Percent != 50 {
		t.Fatalf("second row = %+v", rows[1])
	}
}

func TestTokenChartMarksTodayAndScalesToMax(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	days := dailyTokens([]*runlog.Run{
		runAt(now, 1000, runlog.StatusDone),
		runAt(now.AddDate(0, 0, -1), 500, runlog.StatusDone),
	}, now, 3)
	svg := string(tokenChartSVG(days))
	if !strings.Contains(svg, `class="bar today"`) {
		t.Fatalf("today bar is not accented: %s", svg)
	}
	if !strings.Contains(svg, "11-30") || !strings.Contains(svg, "1k") {
		t.Fatalf("chart labels missing: %s", svg)
	}
	if strings.Contains(svg, "NaN") {
		t.Fatalf("chart produced NaN geometry: %s", svg)
	}
}
