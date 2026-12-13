package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

const (
	// ProfileModeGeneral executes general issue tasks (bugfix, feature, refactor).
	ProfileModeGeneral = "general"
	// ProfileModeVersionSync executes upstream version-sync tasks requiring dsh-task version metadata.
	ProfileModeVersionSync = "version-sync"
	// ProfileModeInvestigate performs read-only root-cause analysis and posts a report without creating a PR.
	ProfileModeInvestigate = "investigate"

	defaultMaxFileSizeBytes int64 = 5 * 1024 * 1024
)

type ProfileConfig struct {
	Mode                     string
	BranchPrefix             string
	UpstreamSubmodule        string
	RequireAuthorAssociation []string
	AllowedAuthors           []string
	ReadFiles                []string
	Instructions             []string
	ReviewInstructions       []string
	SetupCommands            []string
	VerifyCommands           []string
	ForbiddenPaths           []string
	MaxFileSizeBytes         int64
	RunReview                *bool
	RunTaskLog               *bool
	Outcome                  workflow.Outcome
	Nodes                    []workflow.Node
	PollCI                   *bool
	AllowMajor               *bool
	CloseIssueOnMerge        *bool
	AllowPRFeedback          *bool
	Agent                    string
	ImplTimeout              time.Duration
	ReviewTimeout            time.Duration
}

func (p ProfileConfig) ShouldRunReview() bool {
	if p.RunReview == nil {
		return true
	}
	return *p.RunReview
}

func (p ProfileConfig) ShouldRunTaskLog() bool {
	if p.RunTaskLog == nil {
		return true
	}
	return *p.RunTaskLog
}

func (p ProfileConfig) ShouldPollCI() bool {
	if p.PollCI == nil {
		return p.Mode != ProfileModeInvestigate
	}
	return *p.PollCI
}

// ShouldAllowMajor reports whether a major task may start without an approval node.
// The gate is the pull request, not a pause before the work: the worker never merges.
func (p ProfileConfig) ShouldAllowMajor() bool {
	if p.AllowMajor == nil {
		return false
	}
	return *p.AllowMajor
}

func (p ProfileConfig) ShouldCloseIssueOnMerge() bool {
	if p.CloseIssueOnMerge != nil {
		return *p.CloseIssueOnMerge
	}
	return p.Mode != ProfileModeVersionSync
}

func (p ProfileConfig) ShouldAllowPRFeedback() bool {
	if p.AllowPRFeedback != nil {
		return *p.AllowPRFeedback
	}
	return p.Mode != ProfileModeInvestigate
}

func boolPtr(v bool) *bool {
	return &v
}

func BuiltinProfiles() map[string]ProfileConfig {
	return map[string]ProfileConfig{
		"general": {
			Mode:              ProfileModeGeneral,
			BranchPrefix:      "auto/issue-",
			ReadFiles:         []string{"AGENTS.md"},
			ForbiddenPaths:    []string{".github/workflows/"},
			MaxFileSizeBytes:  defaultMaxFileSizeBytes,
			RunReview:         boolPtr(true),
			RunTaskLog:        boolPtr(true),
			CloseIssueOnMerge: boolPtr(true),
		},
		"pstack-sync": {
			Mode:              ProfileModeVersionSync,
			BranchPrefix:      "auto/pstack-",
			UpstreamSubmodule: "upstream/cursor-plugins",
			ReadFiles: []string{
				"AGENTS.md",
				"docs/architecture.md",
				"docs/glossary.md",
				"docs/decisions/AGENTS.md",
				"docs/fork/FEATURE-MAP.md",
				"port/AGENTS.md",
			},
			Instructions: []string{
				"1. Inspect the current submodule state and verify the requested upstream commit in upstream/cursor-plugins.",
				"2. Run the port audit and update port/audit.md and port/audit.lock.json for the new baseline.",
				"3. Regenerate the pstack tree with `pnpm exec vp run generate`.",
				"4. Update port/patches, port/overrides, and port/dsh.md only where the upstream changes require it.",
				"5. Refresh the compatibility tables with `pnpm exec vpx port/release-compatibility.ts`.",
				"6. Always bump package.json to a version greater than the base branch version and add a matching CHANGELOG.md section; the repository CI rejects auto PRs without a version bump.",
				"7. Run `pnpm run vps:check` for the VPS-safe gate. Do not run `pnpm exec vp check` on this host; that full lint gate runs in GitHub Actions.",
				"8. Do not add prose comments to source files. CI rejects them via `node scripts/check-comments.mjs`; the reason belongs in the commit message, CHANGELOG.md, or docs/fork.",
				"9. Record every command you ran and its real outcome; the draft PR body quotes the recorded evidence instead of a bare pass claim.",
			},
			ReviewInstructions: []string{
				"Verify that every generated production script under pstack/skills/*/scripts is represented in the matching runtime/skills/*/scripts source; `node scripts/check-runtime-overrides.mjs` must pass.",
				"Verify that package.json, pstack/plugin.json, CHANGELOG.md, both README compatibility tables, and the audit baseline all agree with the target pstack version.",
				"Do not treat the absence of `vp check` on the VPS as a code failure; `vps:check` is the authoritative local gate and GitHub Actions runs the full lint.",
				"Reject any added prose comment in a source file: it must become a commit message, a CHANGELOG line, or a docs/fork note.",
				"Audit the recorded verification evidence rather than trusting it: a changed file that no recorded command exercises is an unverified change and must be reported as a gap.",
			},
			VerifyCommands: []string{
				"pnpm run vps:check",
			},
			ForbiddenPaths:    []string{".github/workflows/"},
			MaxFileSizeBytes:  defaultMaxFileSizeBytes,
			RunReview:         boolPtr(true),
			RunTaskLog:        boolPtr(true),
			CloseIssueOnMerge: boolPtr(false),
		},
		"dsh-upgrade": {
			Mode:         ProfileModeGeneral,
			BranchPrefix: "auto/dsh-",
			ReadFiles: []string{
				"AGENTS.md",
				"docs/fork/GATES.md",
				"docs/fork/FEATURE-MAP.md",
				"docs/fork/BREAKING-CHECKLIST.md",
			},
			Instructions: []string{
				"1. Move every `@deepseek-ai/dsh…` version in pnpm-workspace.yaml together with `engines.dsh`; CI derives its install version from the catalog via `scripts/dsh-version.mjs`, so do not edit `.github/workflows`. `node scripts/check-dsh-pins.mjs` must pass before anything else.",
				"The DSH baseline follows the rc channel only. An alpha version in pnpm-workspace.yaml, engines.dsh, or the audit baseline is a failure, not a shortcut.",
				"2. Run `pnpm install --ignore-scripts` and `pnpm run typecheck`, then fix the port. Pinning a version that hides the break is not an upgrade.",
				"3. Refresh docs/fork/dsh-api-surface.json with `pnpm run dsh:surface` and explain every removed or reshaped export in the pull request body.",
				"4. Run `node scripts/check-breaking.mjs --base origin/fork/main` and work through the items it names for this diff.",
				"5. Regenerate the compatibility table and bump the package version; the repository CI rejects an auto PR without a version bump.",
				"6. Run `pnpm run vps:check` for the VPS-safe gate. Do not run `pnpm exec vp check` on this host.",
			},
			ReviewInstructions: []string{
				"Treat a green typecheck as evidence about the code this repository compiles, not about behaviour the user will experience; look for a changed runtime shape that still compiles.",
				"A removed or reshaped export must appear in docs/fork/dsh-api-surface.json and in the pull request body, or the upgrade is incomplete.",
				"Version pins, `engines.dsh`, and the audit baseline must name the same release.",
				"Reject any DSH alpha version in the baseline: the port follows rc only.",
			},
			VerifyCommands:    []string{"pnpm run vps:check"},
			ForbiddenPaths:    []string{".github/workflows/"},
			MaxFileSizeBytes:  defaultMaxFileSizeBytes,
			RunReview:         boolPtr(false),
			RunTaskLog:        boolPtr(false),
			CloseIssueOnMerge: boolPtr(false),
			Outcome:           workflow.OutcomeDraftPR,
			Nodes:             dshUpgradeNodes(true),
		},
		"dsh-upgrade-auto": {
			Mode:         ProfileModeGeneral,
			BranchPrefix: "auto/dsh-",
			ReadFiles: []string{
				"AGENTS.md",
				"docs/fork/GATES.md",
				"docs/fork/FEATURE-MAP.md",
				"docs/fork/BREAKING-CHECKLIST.md",
			},
			Instructions: []string{
				"1. Move every `@deepseek-ai/dsh…` version in pnpm-workspace.yaml together with `engines.dsh`; CI derives its install version from the catalog via `scripts/dsh-version.mjs`, so do not edit `.github/workflows`. `node scripts/check-dsh-pins.mjs` must pass before anything else.",
				"The DSH baseline follows the rc channel only. An alpha version in pnpm-workspace.yaml, engines.dsh, or the audit baseline is a failure, not a shortcut.",
				"2. Run `pnpm install --ignore-scripts` and `pnpm run typecheck`, then fix the port. Pinning a version that hides the break is not an upgrade.",
				"3. Refresh docs/fork/dsh-api-surface.json with `pnpm run dsh:surface` and explain every removed or reshaped export in the pull request body.",
				"4. Run `node scripts/check-breaking.mjs --base origin/fork/main` and work through the items it names for this diff.",
				"5. Regenerate the compatibility table and bump the package version; the repository CI rejects an auto PR without a version bump.",
				"6. Run `pnpm run vps:check` for the VPS-safe gate. Do not run `pnpm exec vp check` on this host.",
			},
			ReviewInstructions: []string{
				"Treat a green typecheck as evidence about the code this repository compiles, not about behaviour the user will experience; look for a changed runtime shape that still compiles.",
				"A removed or reshaped export must appear in docs/fork/dsh-api-surface.json and in the pull request body, or the upgrade is incomplete.",
				"Version pins, `engines.dsh`, and the audit baseline must name the same release.",
				"Reject any DSH alpha version in the baseline: the port follows rc only.",
			},
			VerifyCommands:    []string{"pnpm run vps:check"},
			ForbiddenPaths:    []string{".github/workflows/"},
			MaxFileSizeBytes:  defaultMaxFileSizeBytes,
			RunReview:         boolPtr(false),
			RunTaskLog:        boolPtr(false),
			CloseIssueOnMerge: boolPtr(false),
			Outcome:           workflow.OutcomeDraftPR,
			Nodes:             dshUpgradeNodes(false),
		},
		"dsh-bugfix": {
			Mode:         ProfileModeGeneral,
			BranchPrefix: "auto/fix-",
			ReadFiles: []string{
				"AGENTS.md",
				"docs/fork/GATES.md",
				"docs/fork/FEATURE-MAP.md",
				"docs/fork/BREAKING-CHECKLIST.md",
			},
			Instructions: []string{
				"1. Reproduce the bug first and record the failing command or observation.",
				"2. Fix the root cause and add a regression test that fails before the fix and passes after it.",
				"3. Do not bump package.json or any release version; a bug fix is not a release.",
				"4. Run `pnpm run vps:check` and `node scripts/check-breaking.mjs --base origin/fork/main`; report every item it names.",
				"5. Keep the diff limited to the bug. Do not refactor unrelated code or churn comments.",
			},
			ReviewInstructions: []string{
				"Verify the regression test fails on the base revision and passes on the branch.",
				"Reject a version bump, a release-file change, or an unrelated refactor in a bug fix.",
				"Check that the fix addresses the reported behavior, not only the test.",
			},
			VerifyCommands:    []string{"pnpm run vps:check"},
			ForbiddenPaths:    []string{".github/workflows/", "package.json", "pnpm-workspace.yaml", "port/audit.lock.json"},
			MaxFileSizeBytes:  defaultMaxFileSizeBytes,
			RunReview:         boolPtr(true),
			RunTaskLog:        boolPtr(true),
			CloseIssueOnMerge: boolPtr(true),
		},
		"release-sync": {
			Mode:         ProfileModeGeneral,
			BranchPrefix: "auto/release-",
			ReadFiles: []string{
				"docs/fork/RELEASE.md",
				"docs/fork/VERIFY.md",
				"docs/fork/FEATURE-MAP.md",
				"docs/fork/BREAKING-CHECKLIST.md",
				"docs/fork/GATES.md",
				"REVIEW.md",
				"AGENTS.md",
			},
			Instructions: []string{
				"1. Follow docs/fork/RELEASE.md. The DSH baseline follows the rc channel only: an alpha version in engines.dsh, the catalog, the CI install line, or the audit baseline is a failure, not a shortcut.",
				"2. Read the upstream release notes and the tag's diff against docs/fork/upstream-base.json. The pull request body names the upstream tag and commit.",
				"3. Adopt the release's layout and toolchain, regenerate the port, then re-attach the fork-only layers: the runtime/ scripts, the fork tools in src/, and the scripts/ gates.",
				"4. Keep engines.dsh, the catalog, and the audit baseline on one rc version; CI derives its install version from the catalog via scripts/dsh-version.mjs; node scripts/check-dsh-pins.mjs must pass.",
				"5. Set the release field in docs/fork/upstream-base.json to the target tag; that file records the upstream release only, while pstack and dsh versions live in package.json and pnpm-workspace.yaml.",
				"6. Re-run the release gate for the target tag: if it reports hold, write .dsh-decision.json naming the missing rc release instead of producing a partial branch.",
				"7. Run pnpm run vps:check (not vp check) and node scripts/check-breaking.mjs --base origin/fork/main, and confirm every item it names.",
				"8. Do not modify the checks that judge this change. If the release needs a CI node pin or any scripts/ or .github/ change, list each file in the pull request body so the maintainer can attach gate-approved.",
				"9. Self-review against REVIEW.md before finishing: fix every Important finding, cap Nits at five, and never restate a finding already fixed.",
			},
			ReviewInstructions: []string{
				"Read REVIEW.md from the base branch (git show origin/fork/main:REVIEW.md) and apply it.",
				"Verify docs/fork/upstream-base.json names the target release; the pstack and dsh pins in package.json and pnpm-workspace.yaml are the authority for those versions.",
				"Reject any DSH alpha version in engines.dsh, the catalog, the CI install line, or the audit baseline: the baseline follows rc only.",
				"Check that the fork-only layers are re-attached on the new upstream structure: the runtime/ scripts, the src/ tools, and the scripts/ gates still run.",
				"Audit the recorded evidence: a changed file that no recorded command exercises is an unverified change.",
			},
			VerifyCommands:    []string{"pnpm run vps:check"},
			ForbiddenPaths:    []string{".github/workflows/release.yml"},
			MaxFileSizeBytes:  defaultMaxFileSizeBytes,
			RunReview:         boolPtr(false),
			RunTaskLog:        boolPtr(false),
			CloseIssueOnMerge: boolPtr(false),
			Outcome:           workflow.OutcomeDraftPR,
			AllowMajor:        boolPtr(true),
			ImplTimeout:       4 * time.Hour,
			Nodes: []workflow.Node{
				{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial},
				{ID: "fix", Type: workflow.NodeLoop, Max: 3, Until: workflow.UntilGatePassed, OnExhausted: &workflow.Exhausted{
					Then:     workflow.ExhaustPause,
					Question: "上游 release 的验证门禁三轮没过，要人工看方向吗？",
				}, Nodes: []workflow.Node{
					{ID: "repair", Type: workflow.NodeAgent, Preset: workflow.PresetVerifyFix, When: workflow.GuardGateFailed, Session: workflow.SessionPrevious},
					{ID: "gate", Type: workflow.NodeRun, Run: []string{"pnpm run vps:check"}, Evidence: true, OnFailure: workflow.FailureContinue},
				}},
				{ID: "review-runtime", Type: workflow.NodeAgent, Preset: workflow.PresetReview, Focus: "runtime"},
				{ID: "review-port", Type: workflow.NodeAgent, Preset: workflow.PresetReview, Focus: "port"},
				{ID: "review-evidence", Type: workflow.NodeAgent, Preset: workflow.PresetReview, Focus: "evidence"},
				{ID: "apply-review", Type: workflow.NodeAgent, Preset: workflow.PresetApplyReview, Session: workflow.SessionResume},
			},
		},
		"investigate": {
			Mode:              ProfileModeInvestigate,
			BranchPrefix:      "auto/investigate-",
			ReadFiles:         []string{"AGENTS.md"},
			ForbiddenPaths:    []string{".github/workflows/"},
			MaxFileSizeBytes:  defaultMaxFileSizeBytes,
			RunReview:         boolPtr(false),
			RunTaskLog:        boolPtr(false),
			CloseIssueOnMerge: boolPtr(false),
			AllowPRFeedback:   boolPtr(false),
		},
	}
}

func dshUpgradeNodes(includeApproval bool) []workflow.Node {
	nodes := []workflow.Node{
		{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial, Session: workflow.SessionResume},
		{ID: "fix", Type: workflow.NodeLoop, Max: 3, Until: workflow.UntilGatePassed, OnExhausted: &workflow.Exhausted{
			Then:     workflow.ExhaustPause,
			Question: "DSH 升级的门禁三轮没过，要人工看看吗？",
		}, Nodes: []workflow.Node{
			{ID: "repair", Type: workflow.NodeAgent, Preset: workflow.PresetVerifyFix, When: workflow.GuardGateFailed, Session: workflow.SessionPrevious},
			{ID: "gate", Type: workflow.NodeRun, Run: []string{"pnpm run vps:check"}, Evidence: true, OnFailure: workflow.FailureContinue},
		}},
		{ID: "review-runtime", Type: workflow.NodeAgent, Preset: workflow.PresetReview, Focus: "runtime"},
		{ID: "review-port", Type: workflow.NodeAgent, Preset: workflow.PresetReview, Focus: "port"},
		{ID: "review-evidence", Type: workflow.NodeAgent, Preset: workflow.PresetReview, Focus: "evidence"},
		{ID: "apply-review", Type: workflow.NodeAgent, Preset: workflow.PresetApplyReview, Session: workflow.SessionResume},
	}
	if includeApproval {
		nodes = append(nodes, workflow.Node{ID: "confirm", Type: workflow.NodeApproval, Question: "DSH 升级会改变运行时 API，确认可以开 PR 吗？"})
	}
	return nodes
}

func cloneProfile(p ProfileConfig) ProfileConfig {
	out := p
	out.RequireAuthorAssociation = append([]string(nil), p.RequireAuthorAssociation...)
	out.AllowedAuthors = append([]string(nil), p.AllowedAuthors...)
	out.ReadFiles = append([]string(nil), p.ReadFiles...)
	out.Instructions = append([]string(nil), p.Instructions...)
	out.ReviewInstructions = append([]string(nil), p.ReviewInstructions...)
	out.SetupCommands = append([]string(nil), p.SetupCommands...)
	out.VerifyCommands = append([]string(nil), p.VerifyCommands...)
	out.ForbiddenPaths = append([]string(nil), p.ForbiddenPaths...)
	if p.RunReview != nil {
		out.RunReview = boolPtr(*p.RunReview)
	}
	if p.RunTaskLog != nil {
		out.RunTaskLog = boolPtr(*p.RunTaskLog)
	}
	if p.CloseIssueOnMerge != nil {
		out.CloseIssueOnMerge = boolPtr(*p.CloseIssueOnMerge)
	}
	if p.AllowPRFeedback != nil {
		out.AllowPRFeedback = boolPtr(*p.AllowPRFeedback)
	}
	out.AllowMajor = nil
	if p.AllowMajor != nil {
		out.AllowMajor = boolPtr(*p.AllowMajor)
	}
	return out
}

func normalizeProfile(name string, p ProfileConfig) (ProfileConfig, error) {
	if p.Mode == "" {
		p.Mode = ProfileModeGeneral
	}
	if p.Mode != ProfileModeGeneral && p.Mode != ProfileModeVersionSync && p.Mode != ProfileModeInvestigate {
		return ProfileConfig{}, fmt.Errorf("profile %q has invalid mode %q (want %q, %q, or %q)", name, p.Mode, ProfileModeGeneral, ProfileModeVersionSync, ProfileModeInvestigate)
	}
	if strings.TrimSpace(p.BranchPrefix) == "" {
		if p.Mode == ProfileModeVersionSync {
			p.BranchPrefix = "auto/sync-"
		} else {
			p.BranchPrefix = "auto/issue-"
		}
	}
	if len(p.ForbiddenPaths) == 0 {
		p.ForbiddenPaths = []string{".github/workflows/"}
	}
	if p.MaxFileSizeBytes <= 0 {
		p.MaxFileSizeBytes = defaultMaxFileSizeBytes
	}
	if p.Agent != "" && p.Agent != "dsh" && p.Agent != "pi" {
		return ProfileConfig{}, fmt.Errorf("profile %q has invalid agent %q (supported: dsh, pi)", name, p.Agent)
	}
	if p.ImplTimeout < 0 {
		return ProfileConfig{}, fmt.Errorf("profile %q has negative impl_timeout", name)
	}
	if p.ReviewTimeout < 0 {
		return ProfileConfig{}, fmt.Errorf("profile %q has negative review_timeout", name)
	}
	if p.ShouldAllowMajor() && len(p.VerifyCommands) == 0 && !workflow.HasEvidenceRun(p.Nodes) {
		return ProfileConfig{}, fmt.Errorf("profile %q allows unattended major tasks without a verification gate; add verify_commands or an evidence run", name)
	}
	return p, nil
}
