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

// ProfileConfig defines how a class of issues is prepared, prompted, reviewed, verified, and committed.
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
	CloseIssueOnMerge        *bool
	AllowPRFeedback          *bool
	Agent                    string
	ImplTimeout              time.Duration
	ReviewTimeout            time.Duration
}

// ShouldRunReview reports whether the independent review pass is enabled for this profile.
func (p ProfileConfig) ShouldRunReview() bool {
	if p.RunReview == nil {
		return true
	}
	return *p.RunReview
}

// ShouldRunTaskLog reports whether the maintainer task-log pass is enabled for this profile.
func (p ProfileConfig) ShouldRunTaskLog() bool {
	if p.RunTaskLog == nil {
		return true
	}
	return *p.RunTaskLog
}

// ShouldPollCI reports whether the worker waits for remote checks after pushing a branch.
func (p ProfileConfig) ShouldPollCI() bool {
	if p.PollCI == nil {
		return p.Mode != ProfileModeInvestigate
	}
	return *p.PollCI
}

// ShouldCloseIssueOnMerge reports whether draft PR bodies should include "Closes #<N>".
func (p ProfileConfig) ShouldCloseIssueOnMerge() bool {
	if p.CloseIssueOnMerge != nil {
		return *p.CloseIssueOnMerge
	}
	return p.Mode != ProfileModeVersionSync
}

// ShouldAllowPRFeedback reports whether PR review comments should trigger automated follow-up commits.
func (p ProfileConfig) ShouldAllowPRFeedback() bool {
	if p.AllowPRFeedback != nil {
		return *p.AllowPRFeedback
	}
	return p.Mode != ProfileModeInvestigate
}

func boolPtr(v bool) *bool {
	return &v
}

// BuiltinProfiles returns fresh copies of the built-in "general" and "pstack-sync" task profiles.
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
				"1. Move every `@deepseek-ai/dsh…` version in pnpm-workspace.yaml together with `engines.dsh` and the CI install version; `node scripts/check-dsh-pins.mjs` must pass before anything else.",
				"2. Run `pnpm install --ignore-scripts` and `pnpm run typecheck`, then fix the port. Pinning a version that hides the break is not an upgrade.",
				"3. Refresh docs/fork/dsh-api-surface.json with `pnpm run dsh:surface` and explain every removed or reshaped export in the pull request body.",
				"4. Run `node scripts/check-breaking.mjs --base origin/fork/main` and work through the items it names for this diff.",
				"5. Regenerate the compatibility table and bump the package version; the repository CI rejects an auto PR without a version bump.",
				"6. Run `pnpm run vps:check` for the VPS-safe gate. Do not run `pnpm exec vp check` on this host.",
			},
			ReviewInstructions: []string{
				"Treat a green typecheck as evidence about the code this repository compiles, not about behaviour the user will experience; look for a changed runtime shape that still compiles.",
				"A removed or reshaped export must appear in docs/fork/dsh-api-surface.json and in the pull request body, or the upgrade is incomplete.",
				"Version pins, `engines.dsh`, the CI install version, and the audit baseline must name the same release.",
			},
			VerifyCommands:    []string{"pnpm run vps:check"},
			ForbiddenPaths:    []string{".github/workflows/"},
			MaxFileSizeBytes:  defaultMaxFileSizeBytes,
			RunReview:         boolPtr(false),
			RunTaskLog:        boolPtr(false),
			CloseIssueOnMerge: boolPtr(false),
			Outcome:           workflow.OutcomeDraftPR,
			Nodes: []workflow.Node{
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
				{ID: "confirm", Type: workflow.NodeApproval, Question: "DSH 升级会改变运行时 API，确认可以开 PR 吗？"},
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
	return p, nil
}
