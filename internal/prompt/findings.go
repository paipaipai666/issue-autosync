package prompt

import (
	"encoding/json"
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
	current := &Finding{}
	started := false
	startEntry := func() {
		if started {
			findings = append(findings, *current)
		}
		current = &Finding{}
		started = true
	}
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		body, bullet := cutBullet(line)
		if bullet {
			line = body
			if line == "" {
				continue
			}
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		field := normalizeKey(key)
		if bullet {
			if !started || current.Claim != "" || current.has(field) {
				startEntry()
			}
		} else if !started {
			startEntry()
		}
		value = strings.TrimSpace(value)
		switch field {
		case "severity":
			current.Severity = strings.ToLower(value)
		case "file":
			current.File = strings.Trim(value, "`")
		case "claim":
			current.Claim = value
		case "proof":
			current.Proof = value
		}
	}
	if started {
		findings = append(findings, *current)
	}
	readable := make([]Finding, 0, len(findings))
	for _, finding := range findings {
		if strings.TrimSpace(finding.Claim) == "" {
			continue
		}
		readable = append(readable, finding)
	}
	if len(readable) == 0 {
		return nil, false
	}
	return readable, true
}

// ParseFindingsOutput reads findings from an agent reply that may be plain text
// or JSONL. The DSH runner prints JSONL where "<" and ">" arrive as \u003c and
// \u003e, so scanning the raw bytes alone can never find the block.
func ParseFindingsOutput(stdout string) ([]Finding, bool) {
	if findings, found := ParseFindings(stdout); found {
		return findings, true
	}
	var texts []string
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var event struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		if event.Text != "" {
			texts = append(texts, event.Text)
		}
	}
	if len(texts) == 0 {
		return nil, false
	}
	return ParseFindings(strings.Join(texts, "\n"))
}

func (finding Finding) has(field string) bool {
	switch field {
	case "severity":
		return finding.Severity != ""
	case "file":
		return finding.File != ""
	case "claim":
		return finding.Claim != ""
	case "proof":
		return finding.Proof != ""
	}
	return false
}

func cutBullet(line string) (string, bool) {
	for _, prefix := range []string{"-", "*", "+"} {
		rest, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		if rest == "" || rest[0] == ' ' || rest[0] == '\t' {
			return strings.TrimSpace(rest), true
		}
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits < len(line) {
		for _, marker := range []string{".", ")"} {
			rest, ok := strings.CutPrefix(line[digits:], marker)
			if !ok {
				continue
			}
			if rest == "" || rest[0] == ' ' || rest[0] == '\t' {
				return strings.TrimSpace(rest), true
			}
		}
	}
	return "", false
}

func normalizeKey(key string) string {
	key = strings.TrimSpace(key)
	key = strings.Trim(key, "*_`")
	return strings.ToLower(strings.TrimSpace(key))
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
		if strings.TrimSpace(finding.Claim) == "" {
			continue
		}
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
