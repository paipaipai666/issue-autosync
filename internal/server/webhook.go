package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
)

// VerifySignature validates GitHub's X-Hub-Signature-256 header using constant-time comparison.
func VerifySignature(secret string, payload []byte, signatureHeader string) bool {
	if secret == "" || !strings.HasPrefix(signatureHeader, "sha256=") {
		return false
	}
	gotSig, err := hex.DecodeString(strings.TrimPrefix(signatureHeader, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return hmac.Equal(gotSig, mac.Sum(nil))
}

// ParseWebhookEvent inspects a verified GitHub webhook payload and decides whether to enqueue a task.
func ParseWebhookEvent(cfg config.Config, eventType string, payload []byte) (IssueTaskKey, bool, bool, error) {
	switch strings.TrimSpace(eventType) {
	case "ping":
		return IssueTaskKey{}, false, true, nil
	case "issues":
		return parseIssuesEvent(cfg, payload)
	case "issue_comment":
		return parseIssueCommentEvent(cfg, payload)
	case "pull_request_review":
		return parsePRReviewEvent(cfg, payload)
	case "pull_request_review_comment":
		return parsePRReviewCommentEvent(cfg, payload)
	case "pull_request":
		return parsePullRequestMergeEvent(cfg, payload)
	case "check_suite":
		return parseCheckSuiteMergeEvent(cfg, payload)
	default:
		return IssueTaskKey{}, false, false, nil
	}
}

type webhookLabel struct {
	Name string `json:"name"`
}

func parseIssuesEvent(cfg config.Config, payload []byte) (IssueTaskKey, bool, bool, error) {
	var ev struct {
		Action     string `json:"action"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		Issue struct {
			Number int            `json:"number"`
			State  string         `json:"state"`
			Labels []webhookLabel `json:"labels"`
		} `json:"issue"`
		Label *webhookLabel `json:"label"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return IssueTaskKey{}, false, false, fmt.Errorf("decode issues event: %w", err)
	}
	if ev.Action != "opened" && ev.Action != "labeled" && ev.Action != "reopened" {
		return IssueTaskKey{}, false, false, nil
	}
	if !strings.EqualFold(ev.Issue.State, "open") || ev.Issue.Number <= 0 {
		return IssueTaskKey{}, false, false, nil
	}
	target, ok := findConfiguredRepo(cfg, ev.Repository.FullName)
	if !ok {
		return IssueTaskKey{}, false, false, nil
	}
	if hasAnyLabel(ev.Issue.Labels, target.Labels.Running, target.Labels.Done, target.Labels.Failed, target.Labels.NeedsHuman) {
		return IssueTaskKey{}, false, false, nil
	}

	if ev.Action == "labeled" && ev.Label != nil {
		if matchesAnyRoute(target, []webhookLabel{*ev.Label}) {
			return IssueTaskKey{Kind: TaskKindIssue, Repo: target.Repo, IssueNumber: ev.Issue.Number}, true, false, nil
		}
		return IssueTaskKey{}, false, false, nil
	}
	if matchesAnyRoute(target, ev.Issue.Labels) {
		return IssueTaskKey{Kind: TaskKindIssue, Repo: target.Repo, IssueNumber: ev.Issue.Number}, true, false, nil
	}
	return IssueTaskKey{}, false, false, nil
}

func parseIssueCommentEvent(cfg config.Config, payload []byte) (IssueTaskKey, bool, bool, error) {
	var ev struct {
		Action     string `json:"action"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		Issue struct {
			Number      int             `json:"number"`
			State       string          `json:"state"`
			PullRequest json.RawMessage `json:"pull_request"`
			Labels      []webhookLabel  `json:"labels"`
		} `json:"issue"`
		Comment struct {
			Body              string `json:"body"`
			AuthorAssociation string `json:"author_association"`
		} `json:"comment"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return IssueTaskKey{}, false, false, fmt.Errorf("decode issue_comment event: %w", err)
	}
	if ev.Action != "created" || !strings.EqualFold(ev.Issue.State, "open") || ev.Issue.Number <= 0 {
		return IssueTaskKey{}, false, false, nil
	}
	if isAutomatedCommentBody(ev.Comment.Body) {
		return IssueTaskKey{}, false, false, nil
	}
	if !isMaintainerAssociation(ev.Comment.AuthorAssociation) {
		return IssueTaskKey{}, false, false, nil
	}
	target, ok := findConfiguredRepo(cfg, ev.Repository.FullName)
	if !ok {
		return IssueTaskKey{}, false, false, nil
	}
	if len(ev.Issue.PullRequest) > 0 && string(ev.Issue.PullRequest) != "null" {
		if strings.TrimSpace(ev.Comment.Body) == "" {
			return IssueTaskKey{}, false, false, nil
		}
		return IssueTaskKey{Kind: TaskKindPR, Repo: target.Repo, IssueNumber: ev.Issue.Number}, true, false, nil
	}
	if !hasAnyLabel(ev.Issue.Labels, target.Labels.NeedsHuman) || hasAnyLabel(ev.Issue.Labels, target.Labels.Running) {
		return IssueTaskKey{}, false, false, nil
	}
	return IssueTaskKey{Kind: TaskKindIssue, Repo: target.Repo, IssueNumber: ev.Issue.Number}, true, false, nil
}

func parsePRReviewEvent(cfg config.Config, payload []byte) (IssueTaskKey, bool, bool, error) {
	var ev struct {
		Action     string `json:"action"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		PullRequest struct {
			Number int    `json:"number"`
			State  string `json:"state"`
			Head   struct {
				Repo struct {
					FullName string `json:"full_name"`
				} `json:"repo"`
			} `json:"head"`
		} `json:"pull_request"`
		Review struct {
			State             string `json:"state"`
			Body              string `json:"body"`
			AuthorAssociation string `json:"author_association"`
		} `json:"review"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return IssueTaskKey{}, false, false, fmt.Errorf("decode pull_request_review event: %w", err)
	}
	if ev.Action != "submitted" || !strings.EqualFold(ev.PullRequest.State, "open") || ev.PullRequest.Number <= 0 {
		return IssueTaskKey{}, false, false, nil
	}
	if isCrossRepositoryPR(ev.Repository.FullName, ev.PullRequest.Head.Repo.FullName) {
		return IssueTaskKey{}, false, false, nil
	}
	if isAutomatedCommentBody(ev.Review.Body) || !isMaintainerAssociation(ev.Review.AuthorAssociation) {
		return IssueTaskKey{}, false, false, nil
	}
	state := strings.ToLower(strings.TrimSpace(ev.Review.State))
	if state != "changes_requested" && state != "commented" {
		return IssueTaskKey{}, false, false, nil
	}
	if strings.TrimSpace(ev.Review.Body) == "" {
		return IssueTaskKey{}, false, false, nil
	}
	target, ok := findConfiguredRepo(cfg, ev.Repository.FullName)
	if !ok {
		return IssueTaskKey{}, false, false, nil
	}
	return IssueTaskKey{Kind: TaskKindPR, Repo: target.Repo, IssueNumber: ev.PullRequest.Number}, true, false, nil
}

func parsePRReviewCommentEvent(cfg config.Config, payload []byte) (IssueTaskKey, bool, bool, error) {
	var ev struct {
		Action     string `json:"action"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		PullRequest struct {
			Number int    `json:"number"`
			State  string `json:"state"`
			Head   struct {
				Repo struct {
					FullName string `json:"full_name"`
				} `json:"repo"`
			} `json:"head"`
		} `json:"pull_request"`
		Comment struct {
			Body              string `json:"body"`
			AuthorAssociation string `json:"author_association"`
		} `json:"comment"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return IssueTaskKey{}, false, false, fmt.Errorf("decode pull_request_review_comment event: %w", err)
	}
	if ev.Action != "created" || !strings.EqualFold(ev.PullRequest.State, "open") || ev.PullRequest.Number <= 0 {
		return IssueTaskKey{}, false, false, nil
	}
	if isCrossRepositoryPR(ev.Repository.FullName, ev.PullRequest.Head.Repo.FullName) {
		return IssueTaskKey{}, false, false, nil
	}
	if isAutomatedCommentBody(ev.Comment.Body) || strings.TrimSpace(ev.Comment.Body) == "" || !isMaintainerAssociation(ev.Comment.AuthorAssociation) {
		return IssueTaskKey{}, false, false, nil
	}
	target, ok := findConfiguredRepo(cfg, ev.Repository.FullName)
	if !ok {
		return IssueTaskKey{}, false, false, nil
	}
	return IssueTaskKey{Kind: TaskKindPR, Repo: target.Repo, IssueNumber: ev.PullRequest.Number}, true, false, nil
}

func parsePullRequestMergeEvent(cfg config.Config, payload []byte) (IssueTaskKey, bool, bool, error) {
	var ev struct {
		Action     string `json:"action"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		PullRequest struct {
			Number int            `json:"number"`
			State  string         `json:"state"`
			Draft  bool           `json:"draft"`
			Labels []webhookLabel `json:"labels"`
			Base   struct {
				Ref string `json:"ref"`
			} `json:"base"`
			Head struct {
				Ref  string `json:"ref"`
				SHA  string `json:"sha"`
				Repo struct {
					FullName string `json:"full_name"`
				} `json:"repo"`
			} `json:"head"`
		} `json:"pull_request"`
		Label *webhookLabel `json:"label"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return IssueTaskKey{}, false, false, fmt.Errorf("decode pull_request event: %w", err)
	}
	switch ev.Action {
	case "opened", "ready_for_review", "synchronize", "reopened", "labeled":
	default:
		return IssueTaskKey{}, false, false, nil
	}
	if !strings.EqualFold(ev.PullRequest.State, "open") || ev.PullRequest.Number <= 0 {
		return IssueTaskKey{}, false, false, nil
	}
	target, ok := findConfiguredRepo(cfg, ev.Repository.FullName)
	if !ok || !target.Automerge.Enabled() {
		return IssueTaskKey{}, false, false, nil
	}
	if !strings.EqualFold(strings.TrimSpace(ev.PullRequest.Base.Ref), strings.TrimSpace(target.BaseBranch)) {
		return IssueTaskKey{}, false, false, nil
	}
	if isCrossRepositoryPR(ev.Repository.FullName, ev.PullRequest.Head.Repo.FullName) {
		return IssueTaskKey{}, false, false, nil
	}
	if label := target.Automerge.RequireLabel; label != "" && !hasAnyLabel(ev.PullRequest.Labels, label) {
		return IssueTaskKey{}, false, false, nil
	}
	if ev.Action == "labeled" && ev.Label != nil && target.Automerge.RequireLabel != "" && ev.Label.Name != target.Automerge.RequireLabel {
		return IssueTaskKey{}, false, false, nil
	}
	return IssueTaskKey{Kind: TaskKindMerge, Repo: target.Repo, IssueNumber: ev.PullRequest.Number}, true, false, nil
}

func parseCheckSuiteMergeEvent(cfg config.Config, payload []byte) (IssueTaskKey, bool, bool, error) {
	var ev struct {
		Action     string `json:"action"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		CheckSuite struct {
			HeadSHA      string `json:"head_sha"`
			Conclusion   string `json:"conclusion"`
			PullRequests []struct {
				Number int    `json:"number"`
				State  string `json:"state"`
				Base   struct {
					Ref string `json:"ref"`
				} `json:"base"`
				Head struct {
					Ref  string `json:"ref"`
					SHA  string `json:"sha"`
					Repo struct {
						FullName string `json:"full_name"`
					} `json:"repo"`
				} `json:"head"`
			} `json:"pull_requests"`
		} `json:"check_suite"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return IssueTaskKey{}, false, false, fmt.Errorf("decode check_suite event: %w", err)
	}
	if ev.Action != "completed" {
		return IssueTaskKey{}, false, false, nil
	}
	target, ok := findConfiguredRepo(cfg, ev.Repository.FullName)
	if !ok || !target.Automerge.Enabled() {
		return IssueTaskKey{}, false, false, nil
	}
	for _, pr := range ev.CheckSuite.PullRequests {
		if pr.Number <= 0 || !strings.EqualFold(pr.State, "open") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(pr.Base.Ref), strings.TrimSpace(target.BaseBranch)) {
			continue
		}
		if isCrossRepositoryPR(ev.Repository.FullName, pr.Head.Repo.FullName) {
			continue
		}
		if sha := strings.TrimSpace(ev.CheckSuite.HeadSHA); sha != "" && !strings.EqualFold(sha, pr.Head.SHA) {
			continue
		}
		return IssueTaskKey{Kind: TaskKindMerge, Repo: target.Repo, IssueNumber: pr.Number}, true, false, nil
	}
	return IssueTaskKey{}, false, false, nil
}

func isAutomatedCommentBody(body string) bool {
	return metadata.IsWorkerComment(body) || metadata.IsPRHandledComment(body) || metadata.IsProgressComment(body)
}

func isMaintainerAssociation(assoc string) bool {
	switch strings.ToUpper(strings.TrimSpace(assoc)) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	default:
		return false
	}
}

func isCrossRepositoryPR(baseRepo, headRepo string) bool {
	head := strings.TrimSpace(headRepo)
	base := strings.TrimSpace(baseRepo)
	return head != "" && base != "" && !strings.EqualFold(head, base)
}

func findConfiguredRepo(cfg config.Config, fullName string) (config.RepoTarget, bool) {
	for _, target := range cfg.EffectiveRepos() {
		if strings.EqualFold(target.Repo, strings.TrimSpace(fullName)) {
			return target, true
		}
	}
	return config.RepoTarget{}, false
}

func matchesAnyRoute(target config.RepoTarget, labels []webhookLabel) bool {
	for _, route := range target.Routes {
		if hasAnyLabel(labels, route.Label) {
			return true
		}
	}
	return false
}

func hasAnyLabel(labels []webhookLabel, targets ...string) bool {
	for _, item := range labels {
		for _, want := range targets {
			if want != "" && item.Name == want {
				return true
			}
		}
	}
	return false
}
