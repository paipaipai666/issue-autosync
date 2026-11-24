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
