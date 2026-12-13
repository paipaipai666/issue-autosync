package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/risk"
)

const testRiskPolicy = `{
  "checks": {"gate": "Gate surface", "risk": "DSH review"},
  "approval_label": "gate-approved",
  "default": {
    "paths": {"protected": ["scripts/**"], "allowed": ["**"]}
  },
  "policies": {
    "dsh-upgrade-auto": {
      "profile": "dsh-upgrade-auto",
      "branch_prefix": "auto/dsh-",
      "paths": {
        "docs": ["docs/**"],
        "meta": ["package.json"],
        "allowed": ["src/**", "docs/**", "package.json"],
        "protected": ["package.json", "scripts/**"]
      },
      "exempt": {"profiles": ["dsh-upgrade-auto"], "risk": ["patch"], "paths": ["package.json"]},
      "thresholds": {"green": {"hand_loc": 100, "hand_files": 5, "dirs": 2, "vendor_loc": 100, "vendor_files": 5}},
      "signals": []
    }
  }
}`

func riskPR(files []gh.PRFile, labels ...gh.Label) gh.PullRequest {
	return gh.PullRequest{
		Number:       7,
		HeadRefName:  "auto/dsh-7",
		BaseRefName:  "fork/main",
		HeadRefOID:   "abc123",
		Body:         "Automated task for issue #7.\n\n<!-- dsh-pr {\"issue\":7,\"profile\":\"dsh-upgrade-auto\",\"risk\":\"patch\",\"channel\":\"rc\",\"previous_channel\":\"rc\"} -->",
		Labels:       labels,
		Files:        files,
		IsDraft:      true,
		ChangedFiles: len(files),
	}
}

func TestProcessRiskChecksPublishesBothChecks(t *testing.T) {
	ws := newFakeWorkspace(t.TempDir())
	ws.baseFiles[".github/risk-policy.json"] = []byte(testRiskPolicy)
	fake := newFakeRepoGH()
	fake.openPRs = []gh.PullRequest{riskPR([]gh.PRFile{
		{Path: "package.json", Additions: 2, Deletions: 2},
		{Path: "docs/fork/STATUS.md", Additions: 4},
	})}
	worker := &Worker{Workspace: ws}
	if err := worker.ProcessRiskChecks(context.Background(), config.RepoTarget{Repo: "acme/repo", BaseBranch: "fork/main"}, fake.openPRs, fake); err != nil {
		t.Fatal(err)
	}
	if len(fake.createdChecks) != 2 {
		t.Fatalf("created checks = %+v, want gate and risk", fake.createdChecks)
	}
	for _, check := range fake.createdChecks {
		if check.Conclusion != "success" {
			t.Fatalf("check %s = %+v, want success", check.Name, check)
		}
	}
	if fake.createdChecks[0].Name != "Gate surface" || fake.createdChecks[1].Name != "DSH review" {
		t.Fatalf("check names = %+v", fake.createdChecks)
	}
}

func TestProcessRiskChecksFailsProtectedPaths(t *testing.T) {
	ws := newFakeWorkspace(t.TempDir())
	ws.baseFiles[".github/risk-policy.json"] = []byte(testRiskPolicy)
	fake := newFakeRepoGH()
	fake.openPRs = []gh.PullRequest{riskPR([]gh.PRFile{
		{Path: "scripts/check-dsh-pins.mjs", Additions: 2},
	})}
	worker := &Worker{Workspace: ws}
	if err := worker.ProcessRiskChecks(context.Background(), config.RepoTarget{Repo: "acme/repo", BaseBranch: "fork/main"}, fake.openPRs, fake); err != nil {
		t.Fatal(err)
	}
	for _, check := range fake.createdChecks {
		if check.Conclusion != "failure" {
			t.Fatalf("check %s = %+v, want failure", check.Name, check)
		}
	}
}

func TestProcessRiskChecksSkipsCompletedChecks(t *testing.T) {
	ws := newFakeWorkspace(t.TempDir())
	ws.baseFiles[".github/risk-policy.json"] = []byte(testRiskPolicy)
	fake := newFakeRepoGH()
	pr := riskPR([]gh.PRFile{{Path: "package.json", Additions: 1}})
	fake.openPRs = []gh.PullRequest{pr}
	sum := sha256.Sum256([]byte(testRiskPolicy))
	inputs := checkInputs(pr, hex.EncodeToString(sum[:8]))
	gate := gh.CheckRun{Name: "Gate surface", Status: "completed", Conclusion: "success"}
	gate.Output.Summary = "inputs: " + inputs
	fake.checkRuns = []gh.CheckRun{gate}
	worker := &Worker{Workspace: ws}
	if err := worker.ProcessRiskChecks(context.Background(), config.RepoTarget{Repo: "acme/repo", BaseBranch: "fork/main"}, fake.openPRs, fake); err != nil {
		t.Fatal(err)
	}
	if len(fake.createdChecks) != 1 || fake.createdChecks[0].Name != "DSH review" {
		t.Fatalf("created checks = %+v, want only DSH review", fake.createdChecks)
	}
}

func TestProcessRiskChecksPassesUnconfiguredBranches(t *testing.T) {
	ws := newFakeWorkspace(t.TempDir())
	ws.baseFiles[".github/risk-policy.json"] = []byte(testRiskPolicy)
	fake := newFakeRepoGH()
	pr := riskPR([]gh.PRFile{{Path: "docs/readme.md", Additions: 1}})
	pr.HeadRefName = "feature/docs"
	pr.Body = "Manual change."
	fake.openPRs = []gh.PullRequest{pr}
	worker := &Worker{Workspace: ws}
	if err := worker.ProcessRiskChecks(context.Background(), config.RepoTarget{Repo: "acme/repo", BaseBranch: "fork/main"}, fake.openPRs, fake); err != nil {
		t.Fatal(err)
	}
	for _, check := range fake.createdChecks {
		if check.Name == "DSH review" && check.Conclusion != "success" {
			t.Fatalf("unconfigured risk check = %+v, want success", check)
		}
	}
}

func TestProcessRiskChecksWithoutPolicyIsInert(t *testing.T) {
	ws := newFakeWorkspace(t.TempDir())
	fake := newFakeRepoGH()
	fake.openPRs = []gh.PullRequest{riskPR([]gh.PRFile{{Path: "package.json", Additions: 1}})}
	worker := &Worker{Workspace: ws}
	if err := worker.ProcessRiskChecks(context.Background(), config.RepoTarget{Repo: "acme/repo", BaseBranch: "fork/main"}, fake.openPRs, fake); err != nil {
		t.Fatal(err)
	}
	if len(fake.createdChecks) != 0 {
		t.Fatalf("created checks = %+v, want none", fake.createdChecks)
	}
}

func riskConfig(text string) (risk.Config, error) {
	return risk.Parse([]byte(text))
}

func TestRiskPolicyForMatchesTheDSHBranch(t *testing.T) {
	policySet, err := riskConfig(testRiskPolicy)
	if err != nil {
		t.Fatal(err)
	}
	policy, ok := riskPolicyFor(policySet, "", "auto/dsh-7")
	if !ok || !strings.HasPrefix(policy.BranchPrefix, "auto/dsh-") {
		t.Fatalf("riskPolicyFor() = %+v, %v", policy, ok)
	}
}

func TestProcessRiskChecksReevaluatesAfterApproval(t *testing.T) {
	ws := newFakeWorkspace(t.TempDir())
	ws.baseFiles[".github/risk-policy.json"] = []byte(testRiskPolicy)
	fake := newFakeRepoGH()
	pr := riskPR([]gh.PRFile{{Path: "scripts/check-dsh-pins.mjs", Additions: 2}})
	fake.openPRs = []gh.PullRequest{pr}
	worker := &Worker{Workspace: ws}
	target := config.RepoTarget{Repo: "acme/repo", BaseBranch: "fork/main"}
	if err := worker.ProcessRiskChecks(context.Background(), target, fake.openPRs, fake); err != nil {
		t.Fatal(err)
	}
	for _, check := range fake.createdChecks {
		if check.Conclusion != "failure" {
			t.Fatalf("first check %s = %+v, want failure", check.Name, check)
		}
	}
	fake.createdChecks = nil
	pr.Labels = []gh.Label{{Name: "gate-approved"}}
	fake.openPRs = []gh.PullRequest{pr}
	if err := worker.ProcessRiskChecks(context.Background(), target, fake.openPRs, fake); err != nil {
		t.Fatal(err)
	}
	if len(fake.createdChecks) != 2 {
		t.Fatalf("approved created checks = %+v, want two refreshed checks", fake.createdChecks)
	}
	for _, check := range fake.createdChecks {
		if check.Conclusion != "success" {
			t.Fatalf("approved check %s = %+v, want success", check.Name, check)
		}
	}
}

func TestProcessRiskChecksFailsAProfileOnTheWrongBranch(t *testing.T) {
	ws := newFakeWorkspace(t.TempDir())
	ws.baseFiles[".github/risk-policy.json"] = []byte(testRiskPolicy)
	fake := newFakeRepoGH()
	pr := riskPR([]gh.PRFile{{Path: "package.json", Additions: 1}})
	pr.HeadRefName = "feature/wrong-branch"
	fake.openPRs = []gh.PullRequest{pr}
	worker := &Worker{Workspace: ws}
	if err := worker.ProcessRiskChecks(context.Background(), config.RepoTarget{Repo: "acme/repo", BaseBranch: "fork/main"}, fake.openPRs, fake); err != nil {
		t.Fatal(err)
	}
	for _, check := range fake.createdChecks {
		if check.Name == "DSH review" && check.Conclusion != "failure" {
			t.Fatalf("wrong-branch check = %+v, want failure", check)
		}
	}
}
