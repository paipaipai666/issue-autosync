package gh

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/execx"
)

type Label struct {
	Name string `json:"name"`
}

type User struct {
	Login string `json:"login"`
}

type Issue struct {
	Number    int     `json:"number"`
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	Labels    []Label `json:"labels"`
	Author    User    `json:"author"`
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
	Number            int      `json:"number"`
	URL               string   `json:"url"`
	Title             string   `json:"title"`
	Body              string   `json:"body"`
	IsDraft           bool     `json:"isDraft"`
	IsCrossRepository bool     `json:"isCrossRepository"`
	HeadRefName       string   `json:"headRefName"`
	BaseRefName       string   `json:"baseRefName"`
	State             string   `json:"state"`
	HeadRefOID        string   `json:"headRefOid"`
	Mergeable         string   `json:"mergeable"`
	MergeStateStatus  string   `json:"mergeStateStatus"`
	ReviewDecision    string   `json:"reviewDecision"`
	Author            User     `json:"author"`
	Labels            []Label  `json:"labels"`
	MergedAt          string   `json:"mergedAt"`
	ChangedFiles      int      `json:"changedFiles"`
	Files             []PRFile `json:"files"`
}

type PRFile struct {
	Path      string `json:"path"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type PRReview struct {
	ID                int64  `json:"id"`
	State             string `json:"state"`
	Body              string `json:"body"`
	AuthorAssociation string `json:"author_association"`
	SubmittedAt       string `json:"submitted_at"`
	User              User   `json:"user"`
}

type PRReviewComment struct {
	ID                int64  `json:"id"`
	Path              string `json:"path"`
	Line              int    `json:"line"`
	Body              string `json:"body"`
	AuthorAssociation string `json:"author_association"`
	CreatedAt         string `json:"created_at"`
	User              User   `json:"user"`
}

type Client struct {
	Repo        string
	Command     string
	DryRun      bool
	Logger      *log.Logger
	MaxAttempts int
	RetryDelay  time.Duration
}

func New(repo, command string, dryRun bool, logger *log.Logger) *Client {
	if command == "" {
		command = "gh"
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Client{
		Repo:        repo,
		Command:     command,
		DryRun:      dryRun,
		Logger:      logger,
		MaxAttempts: 3,
		RetryDelay:  time.Second,
	}
}

func (client *Client) ForRepo(repo string) *Client {
	clone := *client
	clone.Repo = repo
	return &clone
}

func (client *Client) ListIssues(ctx context.Context, label string) ([]Issue, error) {
	output, err := client.text(ctx, "issue", "list", "--repo", client.Repo, "--state", "open", "--label", label, "--json", "number,title,body,labels,createdAt,url,author", "--limit", "100")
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
	output, err := client.text(ctx, "issue", "view", strconv.Itoa(number), "--repo", client.Repo, "--json", "number,title,body,labels,state,url,author")
	if err != nil {
		return Issue{}, err
	}
	var issue Issue
	if err := json.Unmarshal([]byte(output), &issue); err != nil {
		return Issue{}, fmt.Errorf("decode issue: %w", err)
	}
	return issue, nil
}

func (client *Client) IssueAuthorAssociation(ctx context.Context, number int) (string, error) {
	output, err := client.text(ctx, "api", fmt.Sprintf("repos/%s/issues/%d", client.Repo, number))
	if err != nil {
		return "", err
	}
	var payload struct {
		AuthorAssociation string `json:"author_association"`
	}
	if err := json.Unmarshal([]byte(output), &payload); err != nil {
		return "", fmt.Errorf("decode issue author_association: %w", err)
	}
	return payload.AuthorAssociation, nil
}

// Comments fetches all comments on an issue across all pagination pages.
func (client *Client) Comments(ctx context.Context, number int) ([]Comment, error) {
	return fetchSlurpedPages[Comment](ctx, client, fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", client.Repo, number), "comments")
}

func (client *Client) PRReviews(ctx context.Context, number int) ([]PRReview, error) {
	return fetchSlurpedPages[PRReview](ctx, client, fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", client.Repo, number), "pr reviews")
}

func (client *Client) PRReviewComments(ctx context.Context, number int) ([]PRReviewComment, error) {
	return fetchSlurpedPages[PRReviewComment](ctx, client, fmt.Sprintf("repos/%s/pulls/%d/comments?per_page=100", client.Repo, number), "pr review comments")
}

func fetchSlurpedPages[T any](ctx context.Context, client *Client, endpoint, label string) ([]T, error) {
	output, err := client.text(ctx, "api", "--paginate", "--slurp", endpoint)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return nil, nil
	}
	var pages [][]T
	if err := json.Unmarshal([]byte(trimmed), &pages); err == nil {
		var flat []T
		for _, page := range pages {
			flat = append(flat, page...)
		}
		return flat, nil
	}
	var items []T
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return nil, fmt.Errorf("decode %s: %w", label, err)
	}
	return items, nil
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
	args := []string{"issue", "edit", strconv.Itoa(number), "--repo", client.Repo, "--body-file", "-"}
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh %s", strings.Join(args, " "))
		return nil
	}
	_, err := client.textWithInput(ctx, body, args...)
	return err
}

func (client *Client) EditPullRequestBody(ctx context.Context, number int, body string) error {
	args := []string{"pr", "edit", strconv.Itoa(number), "--repo", client.Repo, "--body-file", "-"}
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh %s", strings.Join(args, " "))
		return nil
	}
	_, err := client.textWithInput(ctx, body, args...)
	return err
}

func (client *Client) Comment(ctx context.Context, number int, body string) error {
	body = strings.TrimRight(body, "\n") + "\n\n<!-- dsh-worker -->"
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh issue comment %d: %s", number, firstLines(body, 8))
		return nil
	}
	_, err := client.textWithInput(ctx, body, "issue", "comment", strconv.Itoa(number), "--repo", client.Repo, "--body-file", "-")
	return err
}

func (client *Client) CreateCommentWithID(ctx context.Context, number int, body string) (int64, error) {
	body = strings.TrimRight(body, "\n") + "\n\n<!-- dsh-worker -->"
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh api create comment on #%d: %s", number, firstLines(body, 4))
		return 0, nil
	}
	payload, err := marshalCommentBody(body)
	if err != nil {
		return 0, err
	}
	output, err := client.textWithInput(ctx, payload, "api", fmt.Sprintf("repos/%s/issues/%d/comments", client.Repo, number), "-X", "POST", "--input", "-")
	if err != nil {
		return 0, err
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(output), &created); err != nil {
		return 0, fmt.Errorf("decode created comment id: %w", err)
	}
	return created.ID, nil
}

func (client *Client) UpdateComment(ctx context.Context, commentID int64, body string) error {
	if commentID <= 0 {
		return nil
	}
	body = strings.TrimRight(body, "\n") + "\n\n<!-- dsh-worker -->"
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh api patch comment %d: %s", commentID, firstLines(body, 4))
		return nil
	}
	payload, err := marshalCommentBody(body)
	if err != nil {
		return err
	}
	_, err = client.textWithInput(ctx, payload, "api", fmt.Sprintf("repos/%s/issues/comments/%d", client.Repo, commentID), "-X", "PATCH", "--input", "-")
	return err
}

func marshalCommentBody(body string) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(struct {
		Body string `json:"body"`
	}{Body: body}); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func (client *Client) Close(ctx context.Context, number int) error {
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh issue close %d", number)
		return nil
	}
	_, err := client.text(ctx, "issue", "close", strconv.Itoa(number), "--repo", client.Repo)
	return err
}

type CheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	DetailsURL string `json:"details_url"`
	Output     struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	} `json:"output"`
}

type WorkflowRun struct {
	DatabaseID   int64  `json:"databaseId"`
	WorkflowName string `json:"workflowName"`
	Conclusion   string `json:"conclusion"`
}

func (client *Client) DispatchCheckRun(ctx context.Context, sha, name, conclusion, title, summary string) error {
	payload, err := json.Marshal(map[string]any{
		"event_type": "issue-autosync-check",
		"client_payload": map[string]string{
			"sha":        sha,
			"name":       name,
			"conclusion": conclusion,
			"title":      title,
			"summary":    summary,
		},
	})
	if err != nil {
		return err
	}
	if client.DryRun {
		client.Logger.Printf("[dry-run] dispatch check %s on %s: %s", name, sha, conclusion)
		return nil
	}
	_, err = client.textWithInput(ctx, string(payload), "api", fmt.Sprintf("repos/%s/dispatches", client.Repo), "-X", "POST", "--input", "-")
	return err
}

func (client *Client) CheckRuns(ctx context.Context, sha string) ([]CheckRun, error) {
	output, err := client.text(ctx, "api", fmt.Sprintf("repos/%s/commits/%s/check-runs?per_page=100", client.Repo, sha))
	if err != nil {
		return nil, err
	}
	var payload struct {
		CheckRuns []CheckRun `json:"check_runs"`
	}
	if err := json.Unmarshal([]byte(output), &payload); err != nil {
		return nil, fmt.Errorf("decode check runs: %w", err)
	}
	return latestCheckRuns(payload.CheckRuns), nil
}

// latestCheckRuns keeps the newest run per check name. A label or reopen event
// can start a second CI run for the same commit and cancel the first; the
// canceled duplicate describes a superseded attempt, not the current state.
func latestCheckRuns(runs []CheckRun) []CheckRun {
	positions := make(map[string]int, len(runs))
	out := make([]CheckRun, 0, len(runs))
	for _, run := range runs {
		index, seen := positions[run.Name]
		if !seen {
			positions[run.Name] = len(out)
			out = append(out, run)
			continue
		}
		if run.ID > out[index].ID {
			out[index] = run
		}
	}
	return out
}

func (client *Client) FailedRunLog(ctx context.Context, branch string, maxLines int) string {
	output, err := client.text(ctx, "run", "list", "--repo", client.Repo, "--branch", branch, "--limit", "5", "--json", "databaseId,conclusion,workflowName")
	if err != nil {
		client.Logger.Printf("warning: list workflow runs for %s: %v", branch, err)
		return ""
	}
	var runs []WorkflowRun
	if err := json.Unmarshal([]byte(output), &runs); err != nil {
		client.Logger.Printf("warning: decode workflow runs for %s: %v", branch, err)
		return ""
	}
	for _, run := range runs {
		if run.Conclusion != "failure" && run.Conclusion != "timed_out" {
			continue
		}
		logOutput, logErr := client.text(ctx, "run", "view", strconv.FormatInt(run.DatabaseID, 10), "--repo", client.Repo, "--log-failed")
		if logErr != nil {
			client.Logger.Printf("warning: read failed log for run %d: %v", run.DatabaseID, logErr)
			continue
		}
		return execx.Tail(logOutput, maxLines)
	}
	return ""
}

func (client *Client) FindDraftPR(ctx context.Context, head string) (*PullRequest, error) {
	output, err := client.text(ctx, "pr", "list", "--repo", client.Repo, "--head", head, "--state", "open", "--json", "number,url,title,body,isDraft,isCrossRepository,headRefName,baseRefName,state")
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

func (client *Client) ListOpenPRs(ctx context.Context) ([]PullRequest, error) {
	output, err := client.text(ctx, "pr", "list", "--repo", client.Repo, "--state", "open", "--limit", "100", "--json", "number,url,title,body,isDraft,isCrossRepository,headRefName,baseRefName,state,headRefOid,mergeable,mergeStateStatus,reviewDecision,author,labels,mergedAt")
	if err != nil {
		return nil, err
	}
	var prs []PullRequest
	if err := json.Unmarshal([]byte(output), &prs); err != nil {
		return nil, fmt.Errorf("decode open pull requests: %w", err)
	}
	return prs, nil
}

func (client *Client) ViewPR(ctx context.Context, number int) (PullRequest, error) {
	output, err := client.text(ctx, "pr", "view", strconv.Itoa(number), "--repo", client.Repo, "--json", "number,url,title,body,isDraft,isCrossRepository,headRefName,baseRefName,state,headRefOid,mergeable,mergeStateStatus,reviewDecision,author,labels,mergedAt,changedFiles,files")
	if err != nil {
		return PullRequest{}, err
	}
	var pr PullRequest
	if err := json.Unmarshal([]byte(output), &pr); err != nil {
		return PullRequest{}, fmt.Errorf("decode pull request: %w", err)
	}
	return pr, nil
}

func (client *Client) MarkPRReady(ctx context.Context, number int) error {
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh pr ready %d --repo %s", number, client.Repo)
		return nil
	}
	_, err := client.text(ctx, "pr", "ready", strconv.Itoa(number), "--repo", client.Repo)
	return err
}

// MergePR merges a pull request only when its head still matches sha. The
// --match-head-commit fence is the last check between review and merge: a push
// that lands in between makes GitHub reject the merge instead of merging a tree
// nobody reviewed.
func (client *Client) MergePR(ctx context.Context, number int, sha, method string) error {
	switch method {
	case "squash", "merge", "rebase":
	default:
		return fmt.Errorf("unsupported merge method %q", method)
	}
	trimmedSHA := strings.TrimSpace(sha)
	if len(trimmedSHA) < 7 {
		return fmt.Errorf("merge fence needs the reviewed head commit, got %q", sha)
	}
	args := []string{
		"pr", "merge", strconv.Itoa(number),
		"--repo", client.Repo,
		"--" + method,
		"--match-head-commit", trimmedSHA,
	}
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh %s", strings.Join(args, " "))
		return nil
	}
	_, err := client.text(ctx, args...)
	return err
}

func PRHasLabel(pr PullRequest, label string) bool {
	if strings.TrimSpace(label) == "" {
		return true
	}
	for _, item := range pr.Labels {
		if strings.EqualFold(item.Name, label) {
			return true
		}
	}
	return false
}

func (client *Client) CreateDraftPR(ctx context.Context, base, head, title, body string) (PullRequest, error) {
	if client.DryRun {
		client.Logger.Printf("[dry-run] gh pr create --draft --base %s --head %s --title %s", base, head, title)
		return PullRequest{URL: "dry-run"}, nil
	}
	output, err := client.textWithInput(ctx, body, "pr", "create", "--repo", client.Repo, "--draft", "--base", base, "--head", head, "--title", title, "--body-file", "-")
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
	return client.textWithInput(ctx, "", args...)
}

func (client *Client) textWithInput(ctx context.Context, input string, args ...string) (string, error) {
	attempts := client.MaxAttempts
	if attempts <= 0 {
		attempts = 3
	}
	delay := client.RetryDelay
	if delay <= 0 {
		delay = time.Second
	}

	var stdout string
	err := execx.RetryTransient(ctx, attempts, delay, func() error {
		attemptCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		result, runErr := execx.RunOK(attemptCtx, client.Command, args, execx.Options{Input: input})
		if runErr != nil {
			return runErr
		}
		stdout = result.Stdout
		return nil
	})
	if err != nil {
		return "", err
	}
	return stdout, nil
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
