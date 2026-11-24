package prompt

import (
	"fmt"
	"sort"
	"strings"
)

type Finding struct {
	Severity string
	File     string
	Claim    string
	Proof    string
}

const findingsOpen = "<findings>"
const findingsClose = "</findings>"

func ParseFindings(text string) ([]Finding, bool) {
	start := strings.Index(text, findingsOpen)
	if start < 0 {
		return nil, false
	}
	end := strings.Index(text[start:], findingsClose)
	if end < 0 {
		return nil, false
	}
	body := strings.TrimSpace(text[start+len(findingsOpen) : start+end])
	if body == "" || strings.EqualFold(body, "none") {
		return nil, true
	}
	var findings []Finding
	var current *Finding
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "-") {
			if current != nil {
				findings = append(findings, *current)
			}
			current = &Finding{}
			line = strings.TrimSpace(strings.TrimPrefix(line, "-"))
			if line == "" {
				continue
			}
		}
		if current == nil {
			current = &Finding{}
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "severity":
			current.Severity = strings.ToLower(value)
		case "file":
			current.File = value
		case "claim":
			current.Claim = value
		case "proof":
			current.Proof = value
		}
	}
	if current != nil {
		findings = append(findings, *current)
	}
	return findings, true
}

func severityRank(severity string) int {
	switch severity {
	case "high":
		return 0
	case "medium":
		return 1
	case "low":
		return 2
	}
	return 3
}

func RenderFindings(findings []Finding) string {
	sorted := make([]Finding, len(findings))
	copy(sorted, findings)
	sort.SliceStable(sorted, func(i, j int) bool {
		return severityRank(sorted[i].Severity) < severityRank(sorted[j].Severity)
	})
	var body strings.Builder
	for _, finding := range sorted {
		severity := finding.Severity
		if severity == "" {
			severity = "unspecified"
		}
		fmt.Fprintf(&body, "- **%s** `%s` — %s\n", severity, finding.File, finding.Claim)
		if proof := strings.TrimSpace(finding.Proof); proof != "" {
			fmt.Fprintf(&body, "  proof: %s\n", proof)
		}
	}
	return body.String()
}

func BuildApplyReview(opts TaskPromptOptions) string {
	base := strings.TrimSpace(opts.BaseBranch)
	if base == "" {
		base = "fork/main"
	}
	lines := []string{
		"You are applying the findings of independent reviewers to an automated GitHub issue task.",
		"",
	}
	lines = append(lines, taskHeaderLines(opts)...)
	lines = append(lines,
		"",
		fmt.Sprintf("The reviewers only read the tree. Their findings are below; the first line of each entry carries the severity, the file, and the claim, and the proof shows why it holds."),
		"",
		findingsOpen,
		strings.TrimSpace(opts.ReviewFindings),
		findingsClose,
		"",
		fmt.Sprintf("Fix the reported findings in the working tree against `origin/%s`.", base),
		"Do not invent work beyond the findings. If a finding is wrong, say so in your reply and leave the tree alone; the worker records that answer.",
		"Do not modify `.dsh-task-log.md`, commit, push, force-push, merge, or change the base branch. The worker handles Git, verification, and task logging.",
	)
	if len(opts.ReadFiles) > 0 {
		lines = append(lines, "", "Follow repository guidelines in:")
		for _, path := range opts.ReadFiles {
			lines = append(lines, "- "+path)
		}
	}
	lines = append(lines, workingRulesWithDecision(opts.DecisionFile, isVersionSync(opts.Mode))...)
	return strings.Join(lines, "\n")
}
