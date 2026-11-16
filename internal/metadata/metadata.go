package metadata

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var metadataPattern = regexp.MustCompile(`(?s)<!--\s*dsh-pstack-sync\s+(\{.*?\})\s*-->`)

type IssueMetadata struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	Commit  string `json:"commit,omitempty"`
	Session string `json:"session,omitempty"`
}

type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type Question struct {
	ID          string   `json:"id"`
	Question    string   `json:"question"`
	Options     []Option `json:"options"`
	Recommended string   `json:"recommended,omitempty"`
}

type Decision struct {
	Questions []Question `json:"questions"`
}

func ParseIssueMetadata(body string) (IssueMetadata, error) {
	match := metadataPattern.FindStringSubmatch(body)
	if match == nil {
		return IssueMetadata{}, fmt.Errorf("issue is missing dsh-pstack-sync metadata")
	}

	var result IssueMetadata
	if err := json.Unmarshal([]byte(match[1]), &result); err != nil {
		return IssueMetadata{}, fmt.Errorf("issue metadata is not valid JSON: %w", err)
	}
	result.Current = strings.TrimSpace(result.Current)
	result.Latest = strings.TrimSpace(result.Latest)
	result.Commit = strings.TrimSpace(result.Commit)
	result.Session = strings.TrimSpace(result.Session)
	if result.Current == "" {
		return IssueMetadata{}, fmt.Errorf("issue metadata is missing current")
	}
	if result.Latest == "" {
		return IssueMetadata{}, fmt.Errorf("issue metadata is missing latest")
	}
	return result, nil
}

func RenderIssueMetadata(value IssueMetadata) string {
	encoded, _ := json.Marshal(value)
	return fmt.Sprintf("<!-- dsh-pstack-sync %s -->", encoded)
}

func ReplaceIssueMetadata(body string, value IssueMetadata) (string, error) {
	location := metadataPattern.FindStringIndex(body)
	if location == nil {
		return "", fmt.Errorf("issue is missing dsh-pstack-sync metadata")
	}
	return body[:location[0]] + RenderIssueMetadata(value) + body[location[1]:], nil
}

func IsWorkerComment(body string) bool {
	return strings.Contains(body, "<!-- dsh-worker -->")
}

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

func RenderDecisionComment(decision Decision) (string, error) {
	if err := ValidateDecision(decision); err != nil {
		return "", err
	}

	var builder strings.Builder
	builder.WriteString("## pstack auto-sync 需要你的决定\n\n")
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
