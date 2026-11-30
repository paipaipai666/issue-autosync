package prompt

import (
	"strings"
	"testing"
)

const sampleFindings = "I read the diff.\n" +
	"<findings>\n" +
	"- severity: high\n" +
	"  file: internal/x.go:12\n" +
	"  claim: the export disappeared\n" +
	"  proof: go build ./... failed with undefined: X\n" +
	"\n" +
	"- severity: low\n" +
	"  file: README.md:3\n" +
	"  claim: the version stamp is stale\n" +
	"  proof: rg 0.5.7 showed 0.5.6\n" +
	"</findings>\n" +
	"Done.\n"

func TestParseFindingsReadsTheBlock(t *testing.T) {
	findings, found := ParseFindings(sampleFindings)
	if !found {
		t.Fatal("the block must be found")
	}
	if len(findings) != 2 {
		t.Fatalf("findings = %d, want 2: %+v", len(findings), findings)
	}
	first := findings[0]
	if first.Severity != "high" || first.File != "internal/x.go:12" {
		t.Fatalf("first finding = %+v", first)
	}
	if !strings.Contains(first.Claim, "export disappeared") || !strings.Contains(first.Proof, "undefined: X") {
		t.Fatalf("first finding text = %+v", first)
	}
	if findings[1].Severity != "low" {
		t.Fatalf("second finding = %+v", findings[1])
	}
}

func TestParseFindingsHandlesNone(t *testing.T) {
	findings, found := ParseFindings("nothing here\n<findings>none</findings>")
	if !found {
		t.Fatal("an explicit none block must be found")
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none", findings)
	}
}

func TestParseFindingsRequiresTheBlock(t *testing.T) {
	if _, found := ParseFindings("severity: high\nfile: x"); found {
		t.Fatal("a finding outside the block is noise and must not be read")
	}
}

func TestRenderFindingsListsBySeverity(t *testing.T) {
	rendered := RenderFindings([]Finding{
		{Severity: "low", File: "README.md:3", Claim: "stale", Proof: "rg"},
		{Severity: "high", File: "internal/x.go:12", Claim: "gone", Proof: "build"},
	})
	high := strings.Index(rendered, "internal/x.go:12")
	low := strings.Index(rendered, "README.md:3")
	if high < 0 || low < 0 || high > low {
		t.Fatalf("high severity must come first, got:\n%s", rendered)
	}
}

func TestParseFindingsAcceptsMarkdownBullets(t *testing.T) {
	text := "<findings>\n" +
		"- **severity**: high\n" +
		"  **file**: `internal/x.go:12`\n" +
		"  **claim**: the export disappeared\n" +
		"  **proof**: go build ./... failed\n" +
		"* severity: low\n" +
		"  file: README.md:3\n" +
		"  claim: the version stamp is stale\n" +
		"  proof: rg 0.5.7 showed 0.5.6\n" +
		"</findings>"
	findings, found := ParseFindings(text)
	if !found {
		t.Fatal("the block must be found")
	}
	if len(findings) != 2 {
		t.Fatalf("findings = %d, want 2: %+v", len(findings), findings)
	}
	if findings[0].Severity != "high" || findings[0].File != "internal/x.go:12" || findings[0].Claim != "the export disappeared" {
		t.Fatalf("first finding = %+v", findings[0])
	}
	if findings[1].Severity != "low" || findings[1].Claim != "the version stamp is stale" {
		t.Fatalf("second finding = %+v", findings[1])
	}
}

func TestParseFindingsDropsEntriesWithoutAClaim(t *testing.T) {
	text := "<findings>\n" +
		"- **high** `internal/x.go:12` — the export disappeared\n" +
		"- severity: low\n" +
		"  file: README.md:3\n" +
		"  claim: the version stamp is stale\n" +
		"</findings>"
	findings, found := ParseFindings(text)
	if !found {
		t.Fatal("the block must be found")
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want only the entry that names a claim", findings)
	}
	if findings[0].Claim != "the version stamp is stale" {
		t.Fatalf("kept the wrong entry: %+v", findings[0])
	}
}

func TestParseFindingsRejectsABlockNothingCanRead(t *testing.T) {
	text := "<findings>\n" +
		"- **high** `internal/x.go:12` — the export disappeared\n" +
		"- **low** `README.md:3` — stale version\n" +
		"</findings>"
	findings, found := ParseFindings(text)
	if found {
		t.Fatalf("a block with no readable finding must not count as a review, got %+v", findings)
	}
}

func TestRenderFindingsSkipsEntriesWithoutAClaim(t *testing.T) {
	rendered := RenderFindings([]Finding{
		{Severity: "high"},
		{Severity: "low", File: "README.md:3", Claim: "stale", Proof: "rg"},
	})
	if strings.Contains(rendered, "unspecified") {
		t.Fatalf("an unreadable entry must not reach the pull request, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "README.md:3") {
		t.Fatalf("the readable entry must stay, got:\n%s", rendered)
	}
}

func TestParseFindingsOutputReadsDshJSONL(t *testing.T) {
	output := `{"type":"status","phase":"step_start"}
{"type":"text","text":"\u003cfindings\u003e\n- severity: high\n  file: internal/x.go:12\n  claim: the export disappeared\n  proof: go build failed\n\u003c/findings\u003e"}
{"type":"final","sessionId":"s-1","text":"\u003cfindings\u003e\n- severity: high\n  file: internal/x.go:12\n  claim: the export disappeared\n  proof: go build failed\n\u003c/findings\u003e"}`

	findings, found := ParseFindingsOutput(output)
	if !found {
		t.Fatal("ParseFindingsOutput() found = false, want the escaped block to be read")
	}
	if len(findings) != 1 {
		t.Fatalf("ParseFindingsOutput() = %d findings, want 1", len(findings))
	}
	if findings[0].Claim != "the export disappeared" {
		t.Fatalf("claim = %q", findings[0].Claim)
	}
}

func TestParseFindingsOutputReadsEscapedNone(t *testing.T) {
	output := `{"type":"final","text":"\u003cfindings\u003enone\u003c/findings\u003e"}`
	findings, found := ParseFindingsOutput(output)
	if !found {
		t.Fatal("ParseFindingsOutput() found = false, want an explicit none to count")
	}
	if len(findings) != 0 {
		t.Fatalf("ParseFindingsOutput() = %d findings, want none", len(findings))
	}
}

func TestParseFindingsOutputKeepsPlainText(t *testing.T) {
	findings, found := ParseFindingsOutput(sampleFindings)
	if !found || len(findings) != 2 {
		t.Fatalf("ParseFindingsOutput() = %d findings, found = %v; want plain text still parsed", len(findings), found)
	}
}

func TestParseFindingsOutputRejectsUnreadableJSONL(t *testing.T) {
	output := `{"type":"text","text":"I reviewed it."}
{"type":"final","text":"looks fine"}`
	if _, found := ParseFindingsOutput(output); found {
		t.Fatal("ParseFindingsOutput() found = true, want an unreadable reply to stay unreadable")
	}
}

func TestBuildApplyReviewCarriesTheFindings(t *testing.T) {
	text := BuildApplyReview(TaskPromptOptions{
		Repo: "acme/backend", BaseBranch: "fork/main", IssueNumber: 7,
		ReviewFindings: "- severity: high\n  file: internal/x.go:12\n  claim: gone\n  proof: build",
	})
	for _, want := range []string{"internal/x.go:12", "Fix the reported findings in the working tree", "Do not invent work beyond the findings"} {
		if !strings.Contains(text, want) {
			t.Fatalf("apply-review prompt must contain %q, got:\n%s", want, text)
		}
	}
}
