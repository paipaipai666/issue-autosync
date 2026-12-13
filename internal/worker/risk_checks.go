package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os/exec"
	"sort"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/risk"
)

const defaultRiskPolicyPath = ".github/risk-policy.json"

// ProcessRiskChecks publishes the configured gate and risk checks for every
// open pull request. The policy lives in the target repository; this worker
// only runs the engine.
func (worker *Worker) ProcessRiskChecks(ctx context.Context, target config.RepoTarget, prs []gh.PullRequest, ghClient RepoGitHub) error {
	if worker.Workspace == nil || ghClient == nil {
		return nil
	}
	if _, err := worker.Workspace.EnsureBaseRepo(ctx, target); err != nil {
		return fmt.Errorf("refresh base repo: %w", err)
	}
	policyPath := strings.TrimSpace(target.RiskPolicy)
	if policyPath == "" {
		policyPath = defaultRiskPolicyPath
	}
	data, found, err := worker.Workspace.BaseFile(ctx, target, policyPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", policyPath, err)
	}
	if !found {
		return nil
	}
	policySet, err := risk.Parse(data)
	if err != nil {
		return fmt.Errorf("parse %s: %w", policyPath, err)
	}
	sum := sha256.Sum256(data)
	policyHash := hex.EncodeToString(sum[:8])
	for _, listed := range prs {
		if listed.IsCrossRepository {
			continue
		}
		if err := worker.riskCheckPR(ctx, target, listed, policySet, policyHash, ghClient); err != nil {
			log.Printf("warning: risk checks for %s PR #%d: %v", target.Repo, listed.Number, err)
		}
	}
	return nil
}

func (worker *Worker) riskCheckPR(ctx context.Context, target config.RepoTarget, listed gh.PullRequest, policySet risk.Config, policyHash string, ghClient RepoGitHub) error {
	pr, err := ghClient.ViewPR(ctx, listed.Number)
	if err != nil {
		return err
	}
	checks, err := ghClient.CheckRuns(ctx, pr.HeadRefOID)
	if err != nil {
		return err
	}
	labels := labelNames(pr.Labels)
	meta, _ := metadata.ParsePRMetadata(pr.Body)
	baseRef := pr.BaseRefName
	if !strings.HasPrefix(baseRef, "origin/") {
		baseRef = "origin/" + baseRef
	}
	riskMeta := risk.Meta{
		Profile:         meta.Profile,
		Risk:            meta.Risk,
		Channel:         meta.Channel,
		PreviousChannel: meta.PreviousChannel,
		Base:            baseRef,
		Head:            "HEAD",
	}
	files := riskFiles(pr.Files)
	inputs := checkInputs(pr, policyHash)
	gatePolicy, _ := policySet.PolicyFor(meta.Profile)
	if !hasCheck(checks, policySet.Checks.Gate, inputs) {
		verdict := risk.Gate(gatePolicy, files, labels, riskMeta, policySet.ApprovalLabel)
		if err := publishCheck(ctx, ghClient, pr, policySet.Checks.Gate, inputs, verdict); err != nil {
			return err
		}
	}
	if hasCheck(checks, policySet.Checks.Risk, inputs) {
		return nil
	}
	riskPolicy, found := riskPolicyFor(policySet, meta.Profile, pr.HeadRefName)
	if !found {
		verdict := risk.Verdict{Check: "risk", Lane: "green", Depth: "light", Pass: true}
		verdict.Reasons = append(verdict.Reasons, "not a configured automated update")
		if policy, ok := policySet.Policies[meta.Profile]; ok && meta.Profile != "" && !policy.Applies(pr.HeadRefName) {
			verdict = risk.Verdict{Check: "risk", Lane: "red", Depth: "deep", Pass: false}
			verdict.Fatal = append(verdict.Fatal, "branch "+pr.HeadRefName+" does not match profile "+meta.Profile)
		}
		return publishCheck(ctx, ghClient, pr, policySet.Checks.Risk, inputs, verdict)
	}
	wtDir, err := worker.Workspace.PreparePRWorktree(ctx, target, pr.Number, pr.HeadRefName)
	if err != nil {
		return fmt.Errorf("prepare PR worktree: %w", err)
	}
	defer func() {
		_ = worker.Workspace.CleanupPRWorktree(context.Background(), target, pr.Number)
	}()
	runner := func(ctx context.Context, command string) (string, error) {
		cmd := exec.CommandContext(ctx, "bash", "-lc", command)
		cmd.Dir = wtDir
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	verdict := risk.Assess(ctx, riskPolicy, riskMeta, files, labels, policySet.ApprovalLabel, runner)
	return publishCheck(ctx, ghClient, pr, policySet.Checks.Risk, inputs, verdict)
}

func riskPolicyFor(policySet risk.Config, profile, branch string) (risk.Policy, bool) {
	if policy, ok := policySet.Policies[profile]; ok && profile != "" {
		if policy.Applies(branch) {
			return policy, true
		}
		return risk.Policy{}, false
	}
	names := make([]string, 0, len(policySet.Policies))
	for name := range policySet.Policies {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		policy := policySet.Policies[name]
		if policy.Applies(branch) {
			return policy, true
		}
	}
	return risk.Policy{}, false
}

func publishCheck(ctx context.Context, ghClient RepoGitHub, pr gh.PullRequest, name, inputs string, verdict risk.Verdict) error {
	conclusion := "success"
	if !verdict.Pass {
		conclusion = "failure"
	}
	title := fmt.Sprintf("%s: %s", name, verdict.Lane)
	if verdict.Depth != "" {
		title += "/" + verdict.Depth
	}
	summary := "inputs: " + inputs + "\n" + verdict.Summary()
	if len(summary) > 6000 {
		summary = summary[:6000] + "\n…"
	}
	return ghClient.DispatchCheckRun(ctx, pr.HeadRefOID, name, conclusion, title, summary)
}

func checkInputs(pr gh.PullRequest, policyHash string) string {
	labels := labelNames(pr.Labels)
	sort.Strings(labels)
	sum := sha256.Sum256([]byte(pr.HeadRefOID + "|" + strings.Join(labels, ",") + "|" + policyHash))
	return hex.EncodeToString(sum[:8])
}

func hasCheck(runs []gh.CheckRun, name, inputs string) bool {
	for _, run := range runs {
		if run.Name == name && run.Status == "completed" && strings.Contains(run.Output.Summary, "inputs: "+inputs) {
			return true
		}
	}
	return false
}

func labelNames(labels []gh.Label) []string {
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		out = append(out, label.Name)
	}
	return out
}

func riskFiles(files []gh.PRFile) []risk.File {
	out := make([]risk.File, 0, len(files))
	for _, file := range files {
		out = append(out, risk.File{Path: file.Path, Additions: file.Additions, Deletions: file.Deletions})
	}
	return out
}
