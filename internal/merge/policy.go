// Package merge decides whether an open pull request may be merged
// automatically. It is a pure policy package: no network, no git, no agent.
package merge

import (
	"fmt"
	"path"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/version"
)

type Check struct {
	Name       string
	Status     string
	Conclusion string
}

type File struct {
	Path      string
	Additions int
	Deletions int
}

// Policy is the repository's merge policy, already validated by config.
type Policy struct {
	MaxRisk            version.Level
	RequireLabel       string
	MaxFiles           int
	MaxLines           int
	ForbiddenPaths     []string
	AllowedChannels    []string
	AllowChannelChange bool
}

// Snapshot is everything the decision reads. It is rebuilt for every run so a
// verdict is never reused across a head commit.
type Snapshot struct {
	State            string
	IsDraft          bool
	CrossRepository  bool
	WorkerOwned      bool
	BaseRefName      string
	BaseBranch       string
	HeadSHA          string
	Risk             version.Level
	Channel          version.Channel
	PreviousChannel  version.Channel
	Labels           []string
	ReviewDecision   string
	Mergeable        string
	MergeStateStatus string
	Checks           []Check
	ChangedFiles     int
	Files            []File
}

// Decision is the deterministic answer. Reasons are stable enough to show in a
// pull request comment and are never empty when Allow is false.
type Decision struct {
	Allow   bool
	Reasons []string
}

func (decision Decision) Blocked() bool { return !decision.Allow }

// Evaluate applies the merge policy. Every failing rule is collected so one
// comment tells the maintainer everything that stands in the way.
func Evaluate(policy Policy, snap Snapshot) Decision {
	var reasons []string
	add := func(format string, args ...any) {
		reasons = append(reasons, fmt.Sprintf(format, args...))
	}

	if !strings.EqualFold(strings.TrimSpace(snap.State), "open") {
		add("pull request is not open (state %q)", strings.TrimSpace(snap.State))
	}
	if snap.CrossRepository {
		add("pull request comes from a fork")
	}
	if !snap.WorkerOwned {
		add("pull request was not opened by the worker")
	}
	if expected := strings.TrimSpace(snap.BaseBranch); expected != "" && !strings.EqualFold(strings.TrimSpace(snap.BaseRefName), expected) {
		add("base branch %q is not %q", strings.TrimSpace(snap.BaseRefName), expected)
	}
	if policy.RequireLabel != "" && !hasLabel(snap.Labels, policy.RequireLabel) {
		add("missing the %q label", policy.RequireLabel)
	}

	maxRisk := policy.MaxRisk
	if maxRisk == "" {
		maxRisk = version.LevelPatch
	}
	switch snap.Risk {
	case version.LevelPatch, version.LevelMinor, version.LevelMajor:
		if maxRisk.Less(snap.Risk) {
			add("risk %s exceeds the allowed %s", snap.Risk, maxRisk)
		}
	case "":
		add("risk tier is unknown")
	default:
		add("risk tier %q is unknown", snap.Risk)
	}

	channel := snap.Channel
	if channel == "" {
		channel = version.ChannelStable
	}
	if !channelAllowed(channel, policy.AllowedChannels) {
		add("channel %s is not eligible for automerge", channel)
	}
	if snap.PreviousChannel != "" && snap.PreviousChannel != channel && !policy.AllowChannelChange {
		add("channel change %s -> %s requires a human", snap.PreviousChannel, channel)
	}

	switch strings.ToUpper(strings.TrimSpace(snap.ReviewDecision)) {
	case "CHANGES_REQUESTED":
		add("a maintainer requested changes")
	}

	switch strings.ToUpper(strings.TrimSpace(snap.Mergeable)) {
	case "MERGEABLE":
	case "CONFLICTING":
		add("pull request has merge conflicts")
	case "":
		add("GitHub has not computed mergeability yet")
	default:
		add("pull request is not mergeable (mergeable=%s)", strings.TrimSpace(snap.Mergeable))
	}

	// A draft PR reports DRAFT instead of CLEAN. The worker marks it ready only
	// after the review passes and re-checks the state before merging, so the
	// draft itself is not a blocker.
	if !snap.IsDraft {
		state := strings.ToUpper(strings.TrimSpace(snap.MergeStateStatus))
		if state != "CLEAN" {
			add("merge state %q is not CLEAN", state)
		}
	}

	if len(snap.Checks) == 0 {
		add("no check runs on head %s", shortSHA(snap.HeadSHA))
	}
	for _, check := range snap.Checks {
		name := strings.TrimSpace(check.Name)
		if name == "" {
			name = "unnamed check"
		}
		if status := strings.ToLower(strings.TrimSpace(check.Status)); status != "completed" {
			add("check %q is %s", name, status)
			continue
		}
		switch strings.ToLower(strings.TrimSpace(check.Conclusion)) {
		case "success", "neutral", "skipped":
		default:
			add("check %q concluded %s", name, strings.TrimSpace(check.Conclusion))
		}
	}

	if len(snap.Files) == 0 {
		add("pull request file list is empty or unavailable")
	}
	if snap.ChangedFiles > len(snap.Files) {
		add("pull request file list is incomplete (%d of %d files)", len(snap.Files), snap.ChangedFiles)
	}
	if policy.MaxFiles > 0 && len(snap.Files) > policy.MaxFiles {
		add("%d changed files exceed the limit of %d", len(snap.Files), policy.MaxFiles)
	}
	if policy.MaxLines > 0 {
		lines := 0
		for _, file := range snap.Files {
			lines += file.Additions + file.Deletions
		}
		if lines > policy.MaxLines {
			add("%d changed lines exceed the limit of %d", lines, policy.MaxLines)
		}
	}
	for _, file := range snap.Files {
		if pattern, blocked := forbiddenPath(file.Path, policy.ForbiddenPaths); blocked {
			add("changed file %q is under forbidden path %q", file.Path, pattern)
		}
	}

	return Decision{Allow: len(reasons) == 0, Reasons: reasons}
}

func RenderReasons(reasons []string) string {
	if len(reasons) == 0 {
		return "- none"
	}
	lines := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		lines = append(lines, "- "+reason)
	}
	return strings.Join(lines, "\n")
}

func channelAllowed(channel version.Channel, allowed []string) bool {
	if !channel.Known() {
		return false
	}
	if len(allowed) == 0 {
		return channel == version.ChannelStable || channel == version.ChannelRC
	}
	for _, candidate := range allowed {
		if strings.EqualFold(strings.TrimSpace(candidate), channel.String()) {
			return true
		}
	}
	return false
}

func hasLabel(labels []string, want string) bool {
	for _, label := range labels {
		if strings.EqualFold(strings.TrimSpace(label), strings.TrimSpace(want)) {
			return true
		}
	}
	return false
}

func forbiddenPath(filePath string, patterns []string) (string, bool) {
	slashPath := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(filePath), `\`, "/"), "./")
	for _, raw := range patterns {
		pattern := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
		pattern = strings.TrimPrefix(pattern, "./")
		if pattern == "" {
			continue
		}
		if strings.HasSuffix(pattern, "/") {
			if strings.HasPrefix(slashPath, pattern) {
				return raw, true
			}
			continue
		}
		if slashPath == pattern || strings.HasPrefix(slashPath, pattern+"/") {
			return raw, true
		}
		// A bare filename such as CODEOWNERS protects that file at any depth.
		if !strings.Contains(pattern, "/") && strings.HasSuffix(slashPath, "/"+pattern) {
			return raw, true
		}
		if matched, err := path.Match(pattern, slashPath); err == nil && matched {
			return raw, true
		}
	}
	return "", false
}

func shortSHA(sha string) string {
	trimmed := strings.TrimSpace(sha)
	if len(trimmed) > 12 {
		return trimmed[:12]
	}
	return trimmed
}
