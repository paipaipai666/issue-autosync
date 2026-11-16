package gh

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/paipaipai666/pstack-autosync/internal/execx"
)

type Label struct {
	Name string `json:"name"`
}

type Issue struct {
	Number    int     `json:"number"`
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	Labels    []Label `json:"labels"`
	CreatedAt string  `json:"createdAt"`
	State     string  `json:"state"`
	URL       string  `json:"url"`
}

type Comment struct {
	Body              string `json:"body"`
	AuthorAssociation string `json:"author_association"`
	CreatedAt         string `json:"created_at"`
	User              struct {
		Login string `json:"login"`
	} `json:"user"`
}

type PullRequest struct {
	Number  int    `json:"number"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	IsDraft bool   `json:"isDraft"`
}

type Client struct {
	Repo    string
	Command string
	DryRun  bool
	Logger  *log.Logger
}

func New(repo, command string, dryRun bool, logger *log.Logger) *Client {
	if command == "" {
		command = "gh"
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Client{Repo: repo, Command: command, DryRun: dryRun, Logger: logger}
}

func (client *Client) ListIssues(ctx context.Context, label string) ([]Issue, error) {
	output, err := client.text(ctx, "issue", "list", "--repo", client.Repo, "--state", "open", "--label", label, "--json", "number,title,body,labels,createdAt,url", "--limit", "100")
	if err != nil {
		return nil, err
	}
	var issues []Issue
	if err := json.Unmarshal([]byte(output), &issues); err != nil {
		return nil, fmt.Errorf("decode issue list: %w", err)
	}
	return issues, nil
}

func (client *Client) ViewIssue(ctx context.Context, number int) (Issue, error) {
	output, err := client.text(ctx, "issue", "view", strconv.Itoa(number), "--repo", client.Repo, "--json", "number,title,body,labels,state,url")
	if err != nil {
		return Issue{}, err
	}
	var issue Issue
	if err := json.Unmarshal([]byte(output), &issue); err != nil {
		return Issue{}, fmt.Errorf("decode issue: %w", err)
	}
	return issue, nil
}

func (client *Client) Comments(ctx context.Context, number int) ([]Comment, error) {
	output, err := client.text(ctx, "api", fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", client.Repo, number))
	if err != nil {
		return nil, err
	}
	var comments []Comment
	if err := json.Unmarshal([]byte(output), &comments); err != nil {
		return nil, fmt.Errorf("decode comments: %w", err)
	}
	return comments, nil
}

func (client *Client) EditLabels(ctx context.Context, number int, add, remove []string) error {
	args := []string{"issue", "edit", strconv.Itoa(number), "--repo", client.Repo}
	for _, label := range add {
		args = append(args, "--add-label", label)
	}
	for _, label := range remove {
		args = append(args, "--remove-label", label)
	}
	if len(add) == 0 && len(remove) == 0 {
		return nil
	}
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh %s", strings.Join(args, " "))
		return nil
	}
	_, err := client.text(ctx, args...)
	return err
}

func (client *Client) EditIssueBody(ctx context.Context, number int, body string) error {
	args := []string{"issue", "edit", strconv.Itoa(number), "--repo", client.Repo, "--body", body}
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh %s", strings.Join(args, " "))
		return nil
	}
	_, err := client.text(ctx, args...)
	return err
}

func (client *Client) Comment(ctx context.Context, number int, body string) error {
	body = strings.TrimRight(body, "\n") + "\n\n<!-- dsh-worker -->"
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh issue comment %d: %s", number, firstLines(body, 8))
		return nil
	}
	_, err := client.text(ctx, "issue", "comment", strconv.Itoa(number), "--repo", client.Repo, "--body", body)
	return err
}

func (client *Client) Close(ctx context.Context, number int) error {
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh issue close %d", number)
		return nil
	}
	_, err := client.text(ctx, "issue", "close", strconv.Itoa(number), "--repo", client.Repo)
	return err
}

func (client *Client) FindDraftPR(ctx context.Context, head string) (*PullRequest, error) {
	output, err := client.text(ctx, "pr", "list", "--repo", client.Repo, "--head", head, "--state", "open", "--json", "number,url,title,isDraft")
	if err != nil {
		return nil, err
	}
	var prs []PullRequest
	if err := json.Unmarshal([]byte(output), &prs); err != nil {
		return nil, fmt.Errorf("decode pull request list: %w", err)
	}
	if len(prs) == 0 {
		return nil, nil
	}
	return &prs[0], nil
}

func (client *Client) CreateDraftPR(ctx context.Context, base, head, title, body string) (PullRequest, error) {
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh pr create --draft --base %s --head %s --title %s", base, head, title)
		return PullRequest{URL: "dry-run"}, nil
	}
	output, err := client.text(ctx, "pr", "create", "--repo", client.Repo, "--draft", "--base", base, "--head", head, "--title", title, "--body", body)
	if err != nil {
		return PullRequest{}, err
	}
	url := strings.TrimSpace(output)
	return PullRequest{Number: prNumber(url), URL: url}, nil
}

func HasLabel(issue Issue, label string) bool {
	for _, item := range issue.Labels {
		if item.Name == label {
			return true
		}
	}
	return false
}

func (client *Client) text(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result, err := execx.RunOK(ctx, client.Command, args, execx.Options{})
	if err != nil {
		return "", err
	}
	return result.Stdout, nil
}

var prNumberPattern = regexp.MustCompile(`/pull/(\d+)`)

func prNumber(url string) int {
	match := prNumberPattern.FindStringSubmatch(url)
	if match == nil {
		return 0
	}
	value, _ := strconv.Atoi(match[1])
	return value
}

func firstLines(value string, count int) string {
	lines := strings.Split(value, "\n")
	if len(lines) > count {
		lines = lines[:count]
	}
	return strings.Join(lines, "\n")
}
