package tasklog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLog(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestParseFindings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "2026-11-21-issue-1.md")
	writeLog(t, dir, filepath.Base(path), `# Task log

## Environment

- linux

## Findings

### vp check crashes
- Category: environment
- Command: `+"`pnpm exec vp check`"+`
- Exit: 134
- Workaround: use `+"`pnpm run vps:check`"+`
- Owner: vps

### stale docs
- Category: spec
- Command: none
- Exit: none
- Workaround: none
- Owner: repo
`)

	findings, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings, got %d: %+v", len(findings), findings)
	}
	first := findings[0]
	if first.Title != "vp check crashes" || first.Category != "environment" || first.Command != "pnpm exec vp check" || first.Exit != "134" || first.Owner != "vps" {
		t.Fatalf("unexpected first finding: %+v", first)
	}
	if findings[1].Category != "spec" || findings[1].Owner != "repo" {
		t.Fatalf("unexpected second finding: %+v", findings[1])
	}
}

func TestParseLegacyObstacles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old.md")
	writeLog(t, dir, "old.md", `# Task log

## Obstacles

- `+"`vp check`"+` fails with oxc_allocator panic
- unrelated prose
`)

	findings, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 {
		t.Fatalf("expected 2 legacy findings, got %d", len(findings))
	}
	if findings[0].Category != "environment" || findings[0].Owner != "vps" {
		t.Fatalf("expected environment/vps, got %+v", findings[0])
	}
}

func TestAggregateGroupsRecurringSignatures(t *testing.T) {
	dir := t.TempDir()
	body := `# Task log

## Findings

### vp check crashes
- Category: environment
- Command: ` + "`pnpm exec vp check`" + `
- Exit: 134
- Workaround: use vps:check
- Owner: vps
`
	writeLog(t, dir, "2026-11-20-issue-1.md", body)
	writeLog(t, dir, "2026-11-21-issue-2.md", body)
	writeLog(t, dir, "2026-11-19-issue-3.md", `# Task log

## Findings

### stale docs
- Category: spec
- Command: none
- Exit: none
- Workaround: none
- Owner: repo
`)

	report, err := Aggregate(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if report.Logs != 3 || report.Findings != 3 || len(report.Groups) != 2 {
		t.Fatalf("unexpected report header: %+v", report)
	}
	if report.Groups[0].Count != 2 {
		t.Fatalf("expected recurring group first, got %+v", report.Groups)
	}
	if report.Groups[0].Category != "environment" {
		t.Fatalf("expected environment group, got %+v", report.Groups[0])
	}
	if !strings.Contains(report.Summary(), "x2") {
		t.Fatalf("summary should include recurring count: %s", report.Summary())
	}
	if !strings.Contains(report.Render(), "latest:") {
		t.Fatalf("render should include latest source: %s", report.Render())
	}
}

func TestAggregateMissingDirectory(t *testing.T) {
	report, err := Aggregate(filepath.Join(t.TempDir(), "missing"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if report.Logs != 0 || len(report.Groups) != 0 {
		t.Fatalf("expected empty report, got %+v", report)
	}
}
