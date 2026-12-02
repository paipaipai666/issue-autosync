package metadata

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/version"
)

var (
	metadataPattern   = regexp.MustCompile(`(?s)<!--\s*dsh-task\s+(\{.*?\})\s*-->`)
	prMetadataPattern = regexp.MustCompile(`(?s)<!--\s*dsh-pr\s+(\{.*?\})\s*-->`)
	legacyPRIssueRe   = regexp.MustCompile(`Automated task for issue #(\d+)`)
	prRiskPattern     = regexp.MustCompile(`(?m)^\s*-\s*Risk:\s*(patch|minor|major)\s*$`)
	commitPattern     = regexp.MustCompile(`^[0-9a-fA-F]{6,40}$`)
)

// PRMetadata stores machine-readable linkage metadata inside automated Draft PR bodies.
type PRMetadata struct {
	Issue   int    `json:"issue"`
	Profile string `json:"profile,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Risk    string `json:"risk,omitempty"`
}

// IssueMetadata represents the hidden JSON state stored inside a GitHub issue body.
type IssueMetadata struct {
	Current   string            `json:"current,omitempty"`
	Latest    string            `json:"latest,omitempty"`
	Commit    string            `json:"commit,omitempty"`
	Session   string            `json:"session,omitempty"`
	Nodes     map[string]string `json:"nodes,omitempty"`
	Pending   string            `json:"pending,omitempty"`
	Profile   string            `json:"profile,omitempty"`
	Branch    string            `json:"branch,omitempty"`
	StartedAt string            `json:"startedAt,omitempty"`
}

// Option represents a selectable choice in a maintainer decision request.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Question represents one product question inside a decision request.
type Question struct {
	ID          string   `json:"id"`
	Question    string   `json:"question"`
	Options     []Option `json:"options"`
	Recommended string   `json:"recommended,omitempty"`
}

// Decision represents the schema of .dsh-decision.json written by the agent.
type Decision struct {
	Questions []Question `json:"questions"`
}

// ParseIssueMetadata extracts required version-sync metadata from an issue body.
func ParseIssueMetadata(body string) (IssueMetadata, error) {
	result, found, err := ParseOptionalTaskState(body)
	if err != nil {
		return IssueMetadata{}, err
	}
	if !found {
		return IssueMetadata{}, fmt.Errorf("issue is missing dsh-task metadata")
	}
	if result.Current == "" {
		return IssueMetadata{}, fmt.Errorf("issue metadata is missing current")
	}
	if result.Latest == "" {
		return IssueMetadata{}, fmt.Errorf("issue metadata is missing latest")
	}
	return result, nil
}

// ParseOptionalTaskState extracts task metadata if a dsh-task block is present.
func ParseOptionalTaskState(body string) (IssueMetadata, bool, error) {
	match := metadataPattern.FindStringSubmatch(body)
	if match == nil {
		return IssueMetadata{}, false, nil
	}

	var result IssueMetadata
	if err := json.Unmarshal([]byte(match[1]), &result); err != nil {
		return IssueMetadata{}, true, fmt.Errorf("issue metadata is not valid JSON: %w", err)
	}
	result.Current = strings.TrimSpace(result.Current)
	result.Latest = strings.TrimSpace(result.Latest)
	result.Commit = strings.TrimSpace(result.Commit)
	result.Session = strings.TrimSpace(result.Session)
	result.Profile = strings.TrimSpace(result.Profile)
	result.Branch = strings.TrimSpace(result.Branch)
	result.StartedAt = strings.TrimSpace(result.StartedAt)

	if err := ValidateMetadataFields(result); err != nil {
		return IssueMetadata{}, true, err
	}
	return result, true, nil
}

// ValidateMetadataFields validates safety invariants on parsed issue metadata fields.
func ValidateMetadataFields(meta IssueMetadata) error {
	if meta.Commit != "" && !commitPattern.MatchString(meta.Commit) {
		return fmt.Errorf("invalid commit sha %q: must be 6-40 hex characters", meta.Commit)
	}
	if meta.Current != "" {
		if err := version.Validate(meta.Current); err != nil {
			return fmt.Errorf("invalid current version: %w", err)
		}
	}
	if meta.Latest != "" {
		if err := version.Validate(meta.Latest); err != nil {
			return fmt.Errorf("invalid latest version: %w", err)
		}
	}
	if meta.Session != "" {
		if strings.HasPrefix(meta.Session, "-") || hasControlOrNewline(meta.Session) {
			return fmt.Errorf("invalid session id %q", meta.Session)
		}
	}
	if meta.Pending != "" && (hasControlOrNewline(meta.Pending) || strings.Contains(meta.Pending, " ")) {
		return fmt.Errorf("invalid pending checkpoint %q", meta.Pending)
	}
	for id, session := range meta.Nodes {
		if id == "" || hasWhitespaceOrControl(id) {
			return fmt.Errorf("invalid node id %q", id)
		}
		if strings.HasPrefix(session, "-") || hasControlOrNewline(session) || strings.Contains(session, " ") {
			return fmt.Errorf("invalid session for node %q: %q", id, session)
		}
	}
	if meta.Profile != "" {
		if strings.HasPrefix(meta.Profile, "-") || hasWhitespaceOrControl(meta.Profile) {
			return fmt.Errorf("invalid profile %q", meta.Profile)
		}
	}
	if meta.Branch != "" {
		if err := validateRefFragment(meta.Branch); err != nil {
			return fmt.Errorf("invalid branch %q: %w", meta.Branch, err)
		}
	}
	if meta.StartedAt != "" && hasControlOrNewline(meta.StartedAt) {
		return fmt.Errorf("invalid startedAt %q", meta.StartedAt)
	}
	return nil
}

func hasControlOrNewline(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasWhitespaceOrControl(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] <= 0x20 || value[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateRefFragment(branch string) error {
	if hasWhitespaceOrControl(branch) {
		return fmt.Errorf("whitespace or control characters are not allowed")
	}
	if strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.HasSuffix(branch, ".lock") {
		return fmt.Errorf("unsafe branch boundary")
	}
	if strings.Contains(branch, "..") || strings.Contains(branch, "@{") || strings.ContainsAny(branch, "~^:?*[\\") {
		return fmt.Errorf("illegal git ref sequence")
	}
	return nil
}

// RenderIssueMetadata serializes IssueMetadata as a hidden HTML comment.
func RenderIssueMetadata(value IssueMetadata) string {
	encoded, _ := json.Marshal(value)
	return fmt.Sprintf("<!-- dsh-task %s -->", encoded)
}

// ReplaceIssueMetadata replaces an existing dsh-task HTML comment inside body.
func ReplaceIssueMetadata(body string, value IssueMetadata) (string, error) {
	location := metadataPattern.FindStringIndex(body)
	if location == nil {
		return "", fmt.Errorf("issue is missing dsh-task metadata")
	}
	return body[:location[0]] + RenderIssueMetadata(value) + body[location[1]:], nil
}

// UpsertIssueMetadata updates an existing dsh-task comment or appends one at the end of body.
func UpsertIssueMetadata(body string, value IssueMetadata) string {
	if updated, err := ReplaceIssueMetadata(body, value); err == nil {
		return updated
	}
	trimmed := strings.TrimRight(body, "\r\n")
	if trimmed == "" {
		return RenderIssueMetadata(value)
	}
	return trimmed + "\n\n" + RenderIssueMetadata(value)
}

// StripIssueMetadata removes the hidden dsh-task HTML comment from body for prompt rendering.
func StripIssueMetadata(body string) string {
	cleaned := metadataPattern.ReplaceAllString(body, "")
	return strings.TrimSpace(cleaned)
}

// IsWorkerComment reports whether comment body was authored by the automation worker.
func IsWorkerComment(body string) bool {
	return strings.Contains(body, "<!-- dsh-worker -->")
}

// IsPRHandledComment reports whether comment body marks PR review feedback as processed.
func IsPRHandledComment(body string) bool {
	return strings.Contains(body, "<!-- dsh-pr-handled -->")
}

// IsProgressComment reports whether comment body is a live progress panel managed by the worker.
func IsProgressComment(body string) bool {
	return strings.Contains(body, "<!-- dsh-progress -->")
}

// RenderPRMetadata serializes PRMetadata as a hidden HTML comment for PR bodies.
func RenderPRMetadata(value PRMetadata) string {
	encoded, _ := json.Marshal(value)
	return fmt.Sprintf("<!-- dsh-pr %s -->", encoded)
}

// ParsePRMetadata extracts PRMetadata from an automated PR body, falling back to legacy title text.
func ParsePRMetadata(body string) (PRMetadata, bool) {
	if match := prMetadataPattern.FindStringSubmatch(body); match != nil {
		var meta PRMetadata
		if err := json.Unmarshal([]byte(match[1]), &meta); err == nil && meta.Issue > 0 {
			meta.Profile = strings.TrimSpace(meta.Profile)
			meta.Branch = strings.TrimSpace(meta.Branch)
			meta.Risk = strings.ToLower(strings.TrimSpace(meta.Risk))
			return meta, true
		}
	}
	if match := legacyPRIssueRe.FindStringSubmatch(body); match != nil {
		if num, err := strconv.Atoi(match[1]); err == nil && num > 0 {
			return PRMetadata{Issue: num}, true
		}
	}
	return PRMetadata{}, false
}

// ParsePRRisk reads the task risk from automated pull request metadata, falling
// back to the visible "- Risk: <level>" line written by older workers.
func ParsePRRisk(body string) (version.Level, bool) {
	if meta, ok := ParsePRMetadata(body); ok && meta.Risk != "" {
		level := version.Level(meta.Risk)
		switch level {
		case version.LevelPatch, version.LevelMinor, version.LevelMajor:
			return level, true
		}
	}
	match := prRiskPattern.FindStringSubmatch(body)
	if match == nil {
		return "", false
	}
	return version.Level(strings.ToLower(match[1])), true
}

// ValidateDecision checks that decision has well-formed unique questions and options.
func ValidateDecision(decision Decision) error {
	if len(decision.Questions) == 0 {
		return fmt.Errorf("decision must contain at least one question")
	}
	ids := make(map[string]bool)
	for _, question := range decision.Questions {
		if strings.TrimSpace(question.Question) == "" {
			return fmt.Errorf("each decision question needs question text")
		}
		if strings.TrimSpace(question.ID) == "" {
			return fmt.Errorf("each decision question needs an id")
		}
		if ids[question.ID] {
			return fmt.Errorf("duplicate decision question id: %s", question.ID)
		}
		ids[question.ID] = true
		if len(question.Options) < 2 {
			return fmt.Errorf("decision question %s needs at least two options", question.ID)
		}
		labels := make(map[string]bool)
		for _, option := range question.Options {
			if strings.TrimSpace(option.Label) == "" {
				return fmt.Errorf("decision question %s has an option without a label", question.ID)
			}
			if labels[option.Label] {
				return fmt.Errorf("decision question %s has duplicate option %s", question.ID, option.Label)
			}
			labels[option.Label] = true
		}
		if question.Recommended != "" && !labels[question.Recommended] {
			return fmt.Errorf("decision question %s recommends an unknown option", question.ID)
		}
	}
	return nil
}

// RenderDecisionComment renders decision questions into GitHub-flavored Markdown.
func RenderDecisionComment(decision Decision) (string, error) {
	if err := ValidateDecision(decision); err != nil {
		return "", err
	}

	var builder strings.Builder
	builder.WriteString("## 自动化任务需要你的决定\n\n")
	builder.WriteString("代码已经推进到需要维护者判断的地方，任务暂停，未创建草稿 PR。\n\n")
	for index, question := range decision.Questions {
		fmt.Fprintf(&builder, "### %d. %s\n\n", index+1, question.Question)
		for _, option := range question.Options {
			suffix := ""
			if option.Label == question.Recommended {
				suffix = " (推荐)"
			}
			fmt.Fprintf(&builder, "- **%s**%s", option.Label, suffix)
			if strings.TrimSpace(option.Description) != "" {
				fmt.Fprintf(&builder, " %s", option.Description)
			}
			builder.WriteString("\n")
		}
		builder.WriteString("\n")
	}
	builder.WriteString("请直接回复选项，例如 `1A 2B`，或写出你的判断。")
	return builder.String(), nil
}
