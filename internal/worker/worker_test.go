package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/notify"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
	wslease "github.com/paipaipai666/issue-autosync/internal/workspace"
)

func TestSaveTaskLog(t *testing.T) {
	workspace := t.TempDir()
	logDir := t.TempDir()
	worker := &Worker{Config: config.Config{Workspace: workspace, LogDir: logDir}}
	if err := os.WriteFile(filepath.Join(workspace, ".dsh-task-log.md"), []byte("# Task log\n\nNothing notable.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := worker.saveTaskLog(7, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(logDir, "task-logs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.Contains(entries[0].Name(), "issue-7.md") {
		t.Fatalf("unexpected task log entries: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".dsh-task-log.md")); !os.IsNotExist(err) {
		t.Fatalf("source task log still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "docs", "fork", "task-logs")); !os.IsNotExist(err) {
		t.Fatalf("task log was written into the repository: %v", err)
	}
}

func TestSaveTaskLogSkipsEmpty(t *testing.T) {
	workspace := t.TempDir()
	logDir := t.TempDir()
	worker := &Worker{Config: config.Config{Workspace: workspace, LogDir: logDir}}
	if err := os.WriteFile(filepath.Join(workspace, ".dsh-task-log.md"), []byte(" \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := worker.saveTaskLog(8, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".dsh-task-log.md")); !os.IsNotExist(err) {
		t.Fatalf("empty task log was not removed: %v", err)
	}
}

func TestFindDecisionReply(t *testing.T) {
	comments := []gh.Comment{
		{Body: "starting", AuthorAssociation: "OWNER"},
		{Body: "## decision\n\n<!-- dsh-decision -->\n\n<!-- dsh-worker -->", AuthorAssociation: "OWNER"},
		{Body: "worker note\n\n<!-- dsh-worker -->", AuthorAssociation: "OWNER"},
		{Body: "1A", AuthorAssociation: "OWNER"},
	}
	answer, ok := FindDecisionReply(comments)
	if !ok || answer != "1A" {
		t.Fatalf("FindDecisionReply() = %q, %v; want 1A, true", answer, ok)
	}
}

func TestFindDecisionReplyIgnoresNonMaintainer(t *testing.T) {
	comments := []gh.Comment{
		{Body: "## decision\n\n<!-- dsh-decision -->", AuthorAssociation: "OWNER"},
		{Body: "1A", AuthorAssociation: "CONTRIBUTOR"},
	}
	if answer, ok := FindDecisionReply(comments); ok {
		t.Fatalf("FindDecisionReply() accepted a contributor reply: %q", answer)
	}
}

func TestFindDecisionReplyWithoutDecision(t *testing.T) {
	if answer, ok := FindDecisionReply([]gh.Comment{{Body: "1A", AuthorAssociation: "OWNER"}}); ok {
		t.Fatalf("FindDecisionReply() found a reply without a decision: %q", answer)
	}
}

type commentLoc struct {
	issue int
	index int
}

type fakeRepoGH struct {
	mu             sync.Mutex
	issues         map[int]gh.Issue
	comments       map[int][]gh.Comment
	commentByID    map[int64]commentLoc
	nextCommentID  int64
	prs            []gh.PullRequest
	openPRs        []gh.PullRequest
	reviews        map[int][]gh.PRReview
	reviewComments map[int][]gh.PRReviewComment
	assoc          map[int]string
	commentHook    func(number int, body string)
	updateCount    int
	checkRuns      []gh.CheckRun
	createdChecks  []gh.CheckRun
	failedRunLog   string
	callsOrder     []string
	prBody         string
	mergeSHA       string
	mergeMethod    string
}

func newFakeRepoGH() *fakeRepoGH {
	return &fakeRepoGH{
		issues:         make(map[int]gh.Issue),
		comments:       make(map[int][]gh.Comment),
		commentByID:    make(map[int64]commentLoc),
		reviews:        make(map[int][]gh.PRReview),
		reviewComments: make(map[int][]gh.PRReviewComment),
		assoc:          make(map[int]string),
	}
}

func (f *fakeRepoGH) addIssue(issue gh.Issue) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issues[issue.Number] = issue
}

func (f *fakeRepoGH) ListIssues(_ context.Context, label string) ([]gh.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []gh.Issue
	for _, iss := range f.issues {
		if gh.HasLabel(iss, label) {
			out = append(out, iss)
		}
	}
	return out, nil
}

func (f *fakeRepoGH) ViewIssue(_ context.Context, number int) (gh.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	iss, ok := f.issues[number]
	if !ok {
		return gh.Issue{}, fmt.Errorf("issue #%d not found", number)
	}
	return iss, nil
}

func (f *fakeRepoGH) IssueAuthorAssociation(_ context.Context, number int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.assoc[number], nil
}

func (f *fakeRepoGH) Comments(_ context.Context, number int) ([]gh.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gh.Comment(nil), f.comments[number]...), nil
}

func (f *fakeRepoGH) EditLabels(_ context.Context, number int, add, remove []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	apply := func(labels []gh.Label) []gh.Label {
		rmSet := make(map[string]bool, len(remove))
		for _, r := range remove {
			rmSet[r] = true
		}
		var kept []gh.Label
		have := make(map[string]bool)
		for _, l := range labels {
			if rmSet[l.Name] {
				continue
			}
			if !have[l.Name] {
				kept = append(kept, l)
				have[l.Name] = true
			}
		}
		for _, a := range add {
			if !have[a] {
				kept = append(kept, gh.Label{Name: a})
				have[a] = true
			}
		}
		return kept
	}
	if iss, ok := f.issues[number]; ok {
		iss.Labels = apply(iss.Labels)
		f.issues[number] = iss
		return nil
	}
	found := false
	for i := range f.openPRs {
		if f.openPRs[i].Number == number {
			f.openPRs[i].Labels = apply(f.openPRs[i].Labels)
			found = true
		}
	}
	for i := range f.prs {
		if f.prs[i].Number == number {
			f.prs[i].Labels = apply(f.prs[i].Labels)
			found = true
		}
	}
	if !found {
		return fmt.Errorf("issue or pull request #%d not found", number)
	}
	return nil
}

func (f *fakeRepoGH) EditIssueBody(_ context.Context, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	iss := f.issues[number]
	iss.Body = body
	f.issues[number] = iss
	return nil
}

func (f *fakeRepoGH) Comment(_ context.Context, number int, body string) error {
	f.mu.Lock()
	f.nextCommentID++
	id := f.nextCommentID
	idx := len(f.comments[number])
	f.comments[number] = append(f.comments[number], gh.Comment{
		Body:              body + "\n\n<!-- dsh-worker -->",
		AuthorAssociation: "OWNER",
		CreatedAt:         time.Now().UTC().Format(time.RFC3339Nano),
	})
	f.commentByID[id] = commentLoc{issue: number, index: idx}
	hook := f.commentHook
	f.mu.Unlock()
	if hook != nil {
		hook(number, body)
	}
	return nil
}

func (f *fakeRepoGH) CreateCommentWithID(_ context.Context, number int, body string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextCommentID++
	id := f.nextCommentID
	idx := len(f.comments[number])
	f.comments[number] = append(f.comments[number], gh.Comment{
		Body:              body + "\n\n<!-- dsh-worker -->",
		AuthorAssociation: "OWNER",
		CreatedAt:         time.Now().UTC().Format(time.RFC3339Nano),
	})
	f.commentByID[id] = commentLoc{issue: number, index: idx}
	return id, nil
}

func (f *fakeRepoGH) UpdateComment(_ context.Context, commentID int64, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	loc, ok := f.commentByID[commentID]
	if !ok {
		return fmt.Errorf("comment %d not found", commentID)
	}
	f.updateCount++
	f.comments[loc.issue][loc.index].Body = body + "\n\n<!-- dsh-worker -->"
	return nil
}

func (f *fakeRepoGH) FindDraftPR(_ context.Context, _ string) (*gh.PullRequest, error) {
	return nil, nil
}

func (f *fakeRepoGH) CheckRuns(_ context.Context, _ string) ([]gh.CheckRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callsOrder = append(f.callsOrder, "checks")
	if f.checkRuns == nil {
		return []gh.CheckRun{{Name: "Check", Status: "completed", Conclusion: "success"}}, nil
	}
	return f.checkRuns, nil
}

func (f *fakeRepoGH) DispatchCheckRun(_ context.Context, sha, name, conclusion, title, summary string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	run := gh.CheckRun{Name: name, Status: "completed", Conclusion: conclusion}
	run.Output.Summary = summary
	f.createdChecks = append(f.createdChecks, run)
	f.checkRuns = append(f.checkRuns, run)
	return nil
}

func (f *fakeRepoGH) FailedRunLog(_ context.Context, _ string, _ int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failedRunLog
}

// EditPullRequestBody records the rewritten body so tests can assert what the
// final PR says after the CI wait.
func (f *fakeRepoGH) EditPullRequestBody(_ context.Context, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callsOrder = append(f.callsOrder, "edit-pr-body")
	for i := range f.prs {
		if f.prs[i].Number == number {
			f.prs[i].Body = body
		}
	}
	f.prBody = body
	return nil
}

func (f *fakeRepoGH) CreateDraftPR(_ context.Context, base, head, title, body string) (gh.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callsOrder = append(f.callsOrder, "create-pr")
	pr := gh.PullRequest{
		Number:      len(f.prs) + 100,
		URL:         fmt.Sprintf("https://github.com/acme/repo/pull/%d", len(f.prs)+100),
		Title:       title,
		Body:        body,
		HeadRefName: head,
		BaseRefName: base,
		State:       "OPEN",
		IsDraft:     true,
	}
	f.prs = append(f.prs, gh.PullRequest{
		Number:      pr.Number,
		URL:         pr.URL,
		Title:       title + "\n" + body,
		Body:        body,
		HeadRefName: head,
		BaseRefName: base,
		State:       "OPEN",
		IsDraft:     true,
	})
	return pr, nil
}

func (f *fakeRepoGH) ListOpenPRs(_ context.Context) ([]gh.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]gh.PullRequest, 0, len(f.openPRs))
	for _, pr := range f.openPRs {
		if strings.EqualFold(pr.State, "OPEN") || pr.State == "" {
			out = append(out, pr)
		}
	}
	return out, nil
}

func (f *fakeRepoGH) ViewPR(_ context.Context, number int) (gh.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, pr := range f.openPRs {
		if pr.Number == number {
			return pr, nil
		}
	}
	for _, pr := range f.prs {
		if pr.Number == number {
			return pr, nil
		}
	}
	return gh.PullRequest{}, fmt.Errorf("PR #%d not found", number)
}

func (f *fakeRepoGH) MarkPRReady(_ context.Context, number int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callsOrder = append(f.callsOrder, "mark-ready")
	found := false
	for i := range f.openPRs {
		if f.openPRs[i].Number == number {
			f.openPRs[i].IsDraft = false
			f.openPRs[i].MergeStateStatus = "CLEAN"
			found = true
		}
	}
	for i := range f.prs {
		if f.prs[i].Number == number {
			f.prs[i].IsDraft = false
			found = true
		}
	}
	if !found {
		return fmt.Errorf("PR #%d not found", number)
	}
	return nil
}

func (f *fakeRepoGH) MergePR(_ context.Context, number int, sha, method string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callsOrder = append(f.callsOrder, "merge")
	f.mergeSHA = sha
	f.mergeMethod = method
	merge := func(pr *gh.PullRequest) error {
		if pr.HeadRefOID != sha {
			return fmt.Errorf("head mismatch: %s", pr.HeadRefOID)
		}
		if pr.IsDraft {
			return fmt.Errorf("cannot merge a draft")
		}
		pr.State = "MERGED"
		pr.MergedAt = "2026-12-02T00:00:00Z"
		return nil
	}
	for i := range f.openPRs {
		if f.openPRs[i].Number == number {
			return merge(&f.openPRs[i])
		}
	}
	for i := range f.prs {
		if f.prs[i].Number == number {
			return merge(&f.prs[i])
		}
	}
	return fmt.Errorf("PR #%d not found", number)
}

func (f *fakeRepoGH) PRReviews(_ context.Context, number int) ([]gh.PRReview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gh.PRReview(nil), f.reviews[number]...), nil
}

func (f *fakeRepoGH) PRReviewComments(_ context.Context, number int) ([]gh.PRReviewComment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gh.PRReviewComment(nil), f.reviewComments[number]...), nil
}

type fakeWorkspace struct {
	mu                 sync.Mutex
	root               string
	worktrees          map[int]string
	prWorktrees        map[int]string
	cleaned            map[int]bool
	prCleaned          map[int]bool
	resumed            map[int]bool
	pushed             map[int]string
	prPushed           map[int]string
	committed          map[int]bool
	prCommitted        map[int]bool
	setupHook          func(issueNumber int, wtDir string)
	prSetupHook        func(prNumber int, wtDir string)
	diffStatVal        string
	upstreamSummaryVal string
	leaseHeld          bool
	leases             map[int]wslease.Lease
	baseFiles          map[string][]byte
}

func newFakeWorkspace(root string) *fakeWorkspace {
	ws := &fakeWorkspace{
		root:        root,
		worktrees:   make(map[int]string),
		prWorktrees: make(map[int]string),
		cleaned:     make(map[int]bool),
		prCleaned:   make(map[int]bool),
		resumed:     make(map[int]bool),
		pushed:      make(map[int]string),
		prPushed:    make(map[int]string),
		committed:   make(map[int]bool),
		prCommitted: make(map[int]bool),
		leases:      make(map[int]wslease.Lease),
		baseFiles:   make(map[string][]byte),
	}
	ws.setupHook = nil
	setInRepoConfig(ws, `{"verify_commands":["echo ok"]}`)
	return ws
}

// setInRepoConfig seeds the governance file on the base branch, which is the
// only place the worker reads it from.
func setInRepoConfig(ws *fakeWorkspace, body string) {
	ws.baseFiles[filepath.Join(".github", "issue-autosync.jsonc")] = []byte(body)
}

// clearInRepoConfig models a deployment with no in-repo governance file.
func clearInRepoConfig(ws *fakeWorkspace) {
	delete(ws.baseFiles, filepath.Join(".github", "issue-autosync.jsonc"))
}

func (w *fakeWorkspace) PrepareWorktree(_ context.Context, _ config.RepoTarget, issueNumber int, _, _, _ string) (string, error) {
	dir := filepath.Join(w.root, fmt.Sprintf("issue-%d", issueNumber))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	w.mu.Lock()
	w.worktrees[issueNumber] = dir
	delete(w.cleaned, issueNumber)
	hook := w.setupHook
	w.mu.Unlock()
	if hook != nil {
		hook(issueNumber, dir)
	}
	return dir, nil
}

func (w *fakeWorkspace) PreparePRWorktree(_ context.Context, _ config.RepoTarget, prNumber int, _ string) (string, error) {
	dir := filepath.Join(w.root, fmt.Sprintf("pr-%d", prNumber))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	w.mu.Lock()
	w.prWorktrees[prNumber] = dir
	delete(w.prCleaned, prNumber)
	hook := w.prSetupHook
	w.mu.Unlock()
	if hook != nil {
		hook(prNumber, dir)
	}
	return dir, nil
}

func (w *fakeWorkspace) ResumeWorktree(_ context.Context, _ config.RepoTarget, issueNumber int, _ string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.resumed[issueNumber] = true
	dir := w.worktrees[issueNumber]
	if dir == "" {
		dir = filepath.Join(w.root, fmt.Sprintf("issue-%d", issueNumber))
		_ = os.MkdirAll(dir, 0o755)
		w.worktrees[issueNumber] = dir
	}
	return dir, nil
}

func (w *fakeWorkspace) CleanupWorktree(_ context.Context, _ config.RepoTarget, issueNumber int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cleaned[issueNumber] = true
	return nil
}

func (w *fakeWorkspace) CleanupPRWorktree(_ context.Context, _ config.RepoTarget, prNumber int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.prCleaned[prNumber] = true
	return nil
}

func (w *fakeWorkspace) DiffCheckIn(_ context.Context, _ string) (bool, string) {
	return true, ""
}

func (w *fakeWorkspace) DiffStatIn(_ context.Context, _, _ string) string {
	return w.diffStatVal
}

func (w *fakeWorkspace) UpstreamSummaryIn(_ context.Context, _, _, _ string) string {
	return w.upstreamSummaryVal
}

func (w *fakeWorkspace) ValidateAndCommitIn(_ context.Context, worktreeDir, _ string, _, _ []string, _ int64) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for num, dir := range w.worktrees {
		if dir == worktreeDir {
			w.committed[num] = true
		}
	}
	for num, dir := range w.prWorktrees {
		if dir == worktreeDir {
			w.prCommitted[num] = true
		}
	}
	return true, nil
}

func (w *fakeWorkspace) PushBranchIn(_ context.Context, worktreeDir, branch string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for num, dir := range w.worktrees {
		if dir == worktreeDir {
			w.pushed[num] = branch
		}
	}
	for num, dir := range w.prWorktrees {
		if dir == worktreeDir {
			w.prPushed[num] = branch
		}
	}
	return nil
}

func (w *fakeWorkspace) EnsureBaseRepo(_ context.Context, _ config.RepoTarget) (string, error) {
	return w.root, nil
}

func (w *fakeWorkspace) BaseFile(_ context.Context, _ config.RepoTarget, relPath string) ([]byte, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	data, ok := w.baseFiles[relPath]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), data...), true, nil
}

func (w *fakeWorkspace) AcquireLease(_ context.Context, _ string, issueNumber int, owner string, ttl time.Duration, now time.Time) (wslease.Lease, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.leaseHeld {
		return wslease.Lease{Ref: wslease.LeaseRef(issueNumber), Owner: "other-host-1", Deadline: now.Add(ttl)}, false, nil
	}
	lease := wslease.Lease{
		Ref:      wslease.LeaseRef(issueNumber),
		SHA:      "lease-sha",
		Owner:    owner,
		Nonce:    "nonce",
		Deadline: now.Add(ttl),
	}
	w.leases[issueNumber] = lease
	return lease, true, nil
}

func (w *fakeWorkspace) PushBranchFenced(_ context.Context, worktreeDir, branch string, _ wslease.Lease) error {
	return w.PushBranchIn(context.Background(), worktreeDir, branch)
}

func (w *fakeWorkspace) ReleaseLease(_ context.Context, _ string, lease wslease.Lease) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for num, held := range w.leases {
		if held.Ref == lease.Ref {
			delete(w.leases, num)
		}
	}
	return nil
}

type agentCall struct {
	Prompt  string
	Session string
	Options execx.Options
}

type fakeAgent struct {
	mu        sync.Mutex
	calls     []agentCall
	handler   func(callIndex int, call agentCall) (execx.Result, error)
	sessionID string
}

func (a *fakeAgent) Name() string { return "dsh" }

func (a *fakeAgent) Run(_ context.Context, promptText, session string, options execx.Options) (execx.Result, error) {
	call := agentCall{Prompt: promptText, Session: session, Options: options}
	a.mu.Lock()
	idx := len(a.calls)
	a.calls = append(a.calls, call)
	handler := a.handler
	sid := a.sessionID
	a.mu.Unlock()
	var result execx.Result
	var err error
	if handler != nil {
		result, err = handler(idx, call)
	} else {
		result = execx.Result{Stdout: fmt.Sprintf(`{"type":"session","sessionId":%q}`, sid)}
	}
	if err == nil && strings.Contains(promptText, "Narrow focus:") && !strings.Contains(result.Stdout, "<findings>") {
		result.Stdout += "\n<findings>none</findings>"
	}
	return result, err
}

func (a *fakeAgent) SessionID(output string) string {
	if strings.Contains(output, `"sessionId"`) && a.sessionID != "" {
		return a.sessionID
	}
	return ""
}

func testTargetConfig(t *testing.T) (config.Config, config.RepoTarget) {
	t.Helper()
	labels := config.Labels{
		Pending:    "agent-task",
		Running:    "auto-sync-running",
		Done:       "auto-sync-done",
		Failed:     "auto-sync-failed",
		NeedsHuman: "needs-human",
	}
	target := config.RepoTarget{
		Repo:              "acme/backend",
		RepoOwner:         "acme",
		RepoName:          "backend",
		BaseBranch:        "main",
		AllowInRepoConfig: true,
		Labels:            labels,
		Routes: []config.RouteConfig{
			{Label: "agent-task", Profile: "general"},
		},
	}
	cfg := config.Config{
		LogDir:              t.TempDir(),
		WorkspaceRoot:       t.TempDir(),
		MaxIssuesPerRun:     5,
		StaleRunningTimeout: 3 * time.Hour,
		VerifyMaxRetries:    1,
		ImplTimeout:         10 * time.Minute,
		ReviewTimeout:       5 * time.Minute,
		TaskLogTimeout:      2 * time.Minute,
		DecisionFile:        ".dsh-decision.json",
		Profiles:            config.BuiltinProfiles(),
		Repos:               []config.RepoTarget{target},
	}
	return cfg, target
}

func TestUngatedProfileFailsBeforeRunningTheAgent(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 77,
		Title:  "Add a warm cache",
		Body:   "Warm the cache on boot.",
		Labels: []gh.Label{{Name: "agent-task"}},
		URL:    "https://github.com/acme/backend/issues/77",
	})

	ws := newFakeWorkspace(t.TempDir())
	ws.setupHook = nil
	clearInRepoConfig(ws)
	ag := &fakeAgent{}

	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		Now:       func() time.Time { return time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC) },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(ag.calls) != 0 {
		t.Fatalf("agent ran %d time(s) without a gate", len(ag.calls))
	}
	if !gh.HasLabel(fakeGH.issues[77], "auto-sync-failed") || gh.HasLabel(fakeGH.issues[77], "auto-sync-running") {
		t.Fatalf("labels = %v, want failed without running", fakeGH.issues[77].Labels)
	}
	var joined strings.Builder
	for _, comment := range fakeGH.comments[77] {
		joined.WriteString(comment.Body)
	}
	if !strings.Contains(joined.String(), "verify_commands") {
		t.Fatalf("failure comment does not explain the missing gate:\n%s", joined.String())
	}
}

func TestCIFailureRunsOneRepairRoundThenNeedsHuman(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	cfg.VerifyMaxRetries = 0
	cfg.CIWaitTimeout = 5 * time.Second
	cfg.CIPollInterval = 10 * time.Millisecond

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{Number: 20, Title: "Add the new flag", Labels: []gh.Label{{Name: "agent-task"}}})
	fakeGH.checkRuns = []gh.CheckRun{{Name: "Check (Linux)", Status: "completed", Conclusion: "failure"}}
	fakeGH.failedRunLog = "src/config.ts:12:5 - error TS2322: Type 'string' is not assignable"

	ws := newFakeWorkspace(t.TempDir())
	ag := &fakeAgent{}

	w := &Worker{Config: cfg, GH: fakeGH, Workspace: ws, Agent: ag}
	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	repaired := false
	for _, call := range ag.calls {
		if strings.Contains(call.Prompt, "error TS2322") {
			repaired = true
		}
	}
	if !repaired {
		t.Fatalf("expected one CI repair round carrying the failing log, prompts: %d calls", len(ag.calls))
	}
	if len(fakeGH.prs) != 1 {
		t.Fatalf("expected a draft PR for human inspection, got %d", len(fakeGH.prs))
	}
	body := fakeGH.prs[0].Body
	if !strings.Contains(body, "GitHub Actions checks on auto/issue-20") || !strings.Contains(body, "— exit 1") {
		t.Fatalf("PR body missing the failed CI record:\n%s", body)
	}
	if !gh.HasLabel(fakeGH.issues[20], "needs-human") {
		t.Fatalf("expected needs-human label, got %+v", fakeGH.issues[20].Labels)
	}
	if gh.HasLabel(fakeGH.issues[20], "auto-sync-done") {
		t.Fatalf("failed CI must not be marked done: %+v", fakeGH.issues[20].Labels)
	}
}

func TestCIDraftsThePullRequestBeforePollingChecks(t *testing.T) {
	t.Setenv("GH_TOKEN", "super-secret-host-token")
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{Number: 51, Title: "Poll CI after the PR exists", Labels: []gh.Label{{Name: "agent-task"}}})
	ws := newFakeWorkspace(t.TempDir())
	setInRepoConfig(ws, `{"verify_commands":["go test ./..."]}`)
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     &fakeAgent{sessionID: "sess-51"},
		VerifyRunner: func(context.Context, string, execx.Options) (execx.Result, error) {
			return execx.Result{ExitCode: 0}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC) },
	}
	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	create, checks := -1, -1
	for i, call := range fakeGH.callsOrder {
		if call == "create-pr" && create < 0 {
			create = i
		}
		if call == "checks" && checks < 0 {
			checks = i
		}
	}
	if create < 0 {
		t.Fatalf("expected a draft PR, call order = %v", fakeGH.callsOrder)
	}
	if checks >= 0 && checks < create {
		t.Fatalf("backend polled checks before the PR existed; call order = %v", fakeGH.callsOrder)
	}
	if !strings.Contains(fakeGH.prBody, "GitHub Actions checks") {
		t.Fatalf("expected the CI result in the final PR body, got %q", fakeGH.prBody)
	}
}

func TestNoCheckRunsDoesNotBlockLanding(t *testing.T) {
	t.Setenv("GH_TOKEN", "super-secret-host-token")
	cfg, _ := testTargetConfig(t)
	cfg.CINoChecksGrace = 0
	fakeGH := newFakeRepoGH()
	fakeGH.checkRuns = []gh.CheckRun{}
	fakeGH.addIssue(gh.Issue{Number: 52, Title: "No workflows on this branch", Labels: []gh.Label{{Name: "agent-task"}}})
	ws := newFakeWorkspace(t.TempDir())
	setInRepoConfig(ws, `{"verify_commands":["go test ./..."]}`)
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     &fakeAgent{sessionID: "sess-52"},
		VerifyRunner: func(context.Context, string, execx.Options) (execx.Result, error) {
			return execx.Result{ExitCode: 0}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC) },
	}
	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	labels := fakeGH.issues[52].Labels
	if slices.ContainsFunc(labels, func(l gh.Label) bool { return l.Name == "needs-human" }) {
		t.Fatalf("an absent CI must not page a human, labels = %v", labels)
	}
	if !slices.ContainsFunc(labels, func(l gh.Label) bool { return l.Name == "auto-sync-done" }) {
		t.Fatalf("expected auto-sync-done, labels = %v", labels)
	}
	if !strings.Contains(fakeGH.prBody, "no check runs appeared") {
		t.Fatalf("expected the PR body to say no checks ran, got %q", fakeGH.prBody)
	}
}

func TestGeneralIssueEndToEnd(t *testing.T) {
	t.Setenv("GH_TOKEN", "super-secret-host-token")
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 42,
		Title:  "Handle empty config file",
		Body:   "Please return a clean error instead of panicking.",
		Labels: []gh.Label{{Name: "agent-task"}},
		URL:    "https://github.com/acme/backend/issues/42",
	})
	fakeGH.comments[42] = []gh.Comment{
		{Body: "Check cmd/main.go as well.", AuthorAssociation: "MEMBER"},
	}

	ws := newFakeWorkspace(t.TempDir())
	ws.diffStatVal = " config.go | 5 +++--\n 1 file changed"
	setInRepoConfig(ws, `{"verify_commands":["go test ./..."]}`)

	ag := &fakeAgent{sessionID: "sess-42"}
	var verifyCalls []string

	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, script string, opts execx.Options) (execx.Result, error) {
			verifyCalls = append(verifyCalls, script)
			return execx.Result{Stdout: "ok  \tacme/backend\t0.012s", ExitCode: 0}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC) },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if len(ag.calls) != 6 { // impl, three narrow reviews, apply-review, task-log
		t.Fatalf("expected 6 agent calls, got %d", len(ag.calls))
	}
	joinedEnv := strings.Join(ag.calls[0].Options.Env, "\n")
	if strings.Contains(joinedEnv, "GH_TOKEN=super-secret-host-token") {
		t.Fatalf("agent env leaked GH_TOKEN")
	}
	if !strings.Contains(ag.calls[0].Prompt, "Check cmd/main.go as well.") {
		t.Fatalf("initial prompt missing maintainer note:\n%s", ag.calls[0].Prompt)
	}
	if len(verifyCalls) != 2 || verifyCalls[0] != "go test ./..." || verifyCalls[1] != "go test ./..." {
		t.Fatalf("verifyCalls = %#v, want baseline then gate for go test ./...", verifyCalls)
	}
	if !ws.cleaned[42] || ws.pushed[42] != "auto/issue-42" {
		t.Fatalf("worktree cleanup/push mismatch: cleaned=%v pushed=%v", ws.cleaned, ws.pushed)
	}
	if !gh.HasLabel(fakeGH.issues[42], "auto-sync-done") || gh.HasLabel(fakeGH.issues[42], "auto-sync-running") {
		t.Fatalf("unexpected final labels: %+v", fakeGH.issues[42].Labels)
	}
	if len(fakeGH.prs) != 1 || !strings.Contains(fakeGH.prs[0].Title, "Fix #42:") || !strings.Contains(fakeGH.prs[0].Title, "Closes #42") {
		t.Fatalf("unexpected PRs: %+v", fakeGH.prs)
	}
	body := fakeGH.prs[0].Body
	if !strings.Contains(body, "## Verification") || !strings.Contains(body, "`go test ./...` — exit 0") {
		t.Fatalf("PR body missing verification evidence:\n%s", body)
	}
	if strings.Contains(body, "Verification gate: passed") {
		t.Fatalf("PR body still claims a gate passed without evidence:\n%s", body)
	}
	if !strings.Contains(body, "ok  \tacme/backend") {
		t.Fatalf("PR body missing recorded command output:\n%s", body)
	}
}

func TestNeedsHumanPauseAndResumeAcrossConcurrentIssue(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 1,
		Title:  "Ambiguous UX change",
		Body:   "Update CLI flag behavior.",
		Labels: []gh.Label{{Name: "agent-task"}},
	})
	fakeGH.addIssue(gh.Issue{
		Number: 2,
		Title:  "Simple typo",
		Body:   "Fix README typo.",
		Labels: []gh.Label{{Name: "agent-task"}},
	})

	ws := newFakeWorkspace(t.TempDir())
	ag := &fakeAgent{
		sessionID: "sess-1",
		handler: func(_ int, call agentCall) (execx.Result, error) {
			if strings.Contains(call.Prompt, "Issue: #1") &&
				strings.Contains(call.Prompt, "You are running an automated GitHub issue task") &&
				!strings.Contains(call.Prompt, "1A") {
				_ = os.WriteFile(filepath.Join(call.Options.Dir, ".dsh-decision.json"), []byte(`{
					"questions":[{"id":"flag","question":"Pick flag","options":[{"label":"A","description":"--all"},{"label":"B","description":"--every"}],"recommended":"A"}]
				}`), 0o644)
				_ = os.WriteFile(filepath.Join(call.Options.Dir, "wip.txt"), []byte("keep me"), 0o644)
				return execx.Result{Stdout: `{"type":"session","sessionId":"sess-1"}`}, nil
			}
			return execx.Result{}, nil
		},
	}

	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
			return execx.Result{}, nil
		},
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("first Run() error = %v", err)
	}
	if !gh.HasLabel(fakeGH.issues[1], "needs-human") || ws.cleaned[1] {
		t.Fatalf("Issue #1 should be paused with intact worktree: labels=%+v cleaned=%v", fakeGH.issues[1].Labels, ws.cleaned[1])
	}
	if !gh.HasLabel(fakeGH.issues[2], "auto-sync-done") || !ws.cleaned[2] {
		t.Fatalf("Issue #2 should have completed and cleaned up: labels=%+v cleaned=%v", fakeGH.issues[2].Labels, ws.cleaned[2])
	}

	fakeGH.comments[1] = append(fakeGH.comments[1], gh.Comment{
		Body:              "1A",
		AuthorAssociation: "OWNER",
	})

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("second Run() error = %v", err)
	}
	if !ws.resumed[1] || !ws.cleaned[1] || !gh.HasLabel(fakeGH.issues[1], "auto-sync-done") {
		t.Fatalf("Issue #1 resume failed: resumed=%v cleaned=%v labels=%+v", ws.resumed[1], ws.cleaned[1], fakeGH.issues[1].Labels)
	}
	wipData, err := os.ReadFile(filepath.Join(ws.worktrees[1], "wip.txt"))
	if err != nil || string(wipData) != "keep me" {
		t.Fatalf("paused worktree file lost across concurrent run: %q, %v", string(wipData), err)
	}
	var resumedCall *agentCall
	for i := range ag.calls {
		if strings.Contains(ag.calls[i].Prompt, "The maintainer answered") {
			resumedCall = &ag.calls[i]
			break
		}
	}
	if resumedCall == nil || resumedCall.Session != "sess-1" || !strings.Contains(resumedCall.Prompt, "1A") {
		t.Fatalf("expected resumed call with session sess-1 and answer 1A, got %+v", resumedCall)
	}
}

func TestVerifyGateSelfHealAndFailure(t *testing.T) {
	t.Run("self-heal succeeds on retry", func(t *testing.T) {
		cfg, _ := testTargetConfig(t)
		p := cfg.Profiles["general"]
		p.VerifyCommands = []string{"go test ./..."}
		cfg.Profiles["general"] = p

		fakeGH := newFakeRepoGH()
		fakeGH.addIssue(gh.Issue{Number: 10, Title: "Broken test", Labels: []gh.Label{{Name: "agent-task"}}})
		ws := newFakeWorkspace(t.TempDir())
		setInRepoConfig(ws, `{"verify_commands":["go test ./..."]}`)
		ag := &fakeAgent{}

		attempts := 0
		w := &Worker{
			Config:    cfg,
			GH:        fakeGH,
			Workspace: ws,
			Agent:     ag,
			VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
				attempts++
				if attempts == 2 {
					return execx.Result{ExitCode: 1}, errors.New("FAIL TestConfig")
				}
				return execx.Result{}, nil
			},
		}

		if err := w.Run(context.Background()); err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if attempts != 3 || !gh.HasLabel(fakeGH.issues[10], "auto-sync-done") {
			t.Fatalf("expected 3 verify attempts and done label, attempts=%d labels=%+v", attempts, fakeGH.issues[10].Labels)
		}
		if len(ag.calls) != 7 { // impl, verify-fix, three narrow reviews, apply-review, task-log
			t.Fatalf("expected 7 agent calls including verify-fix, got %d", len(ag.calls))
		}
		if !strings.Contains(ag.calls[1].Prompt, "FAIL TestConfig") {
			t.Fatalf("verify-fix prompt missing failure detail:\n%s", ag.calls[1].Prompt)
		}
		if !strings.Contains(ag.calls[2].Prompt, "Treat it as a claim to audit") || !strings.Contains(ag.calls[2].Prompt, "go test ./...") {
			t.Fatalf("review prompt missing verification evidence:\n%s", ag.calls[2].Prompt)
		}
	})

	t.Run("exhausted retries mark failed", func(t *testing.T) {
		cfg, _ := testTargetConfig(t)
		p := cfg.Profiles["general"]
		p.VerifyCommands = []string{"go test ./..."}
		cfg.Profiles["general"] = p

		fakeGH := newFakeRepoGH()
		fakeGH.addIssue(gh.Issue{Number: 11, Title: "Always failing", Labels: []gh.Label{{Name: "agent-task"}}})
		ws := newFakeWorkspace(t.TempDir())
		ag := &fakeAgent{}

		w := &Worker{
			Config:    cfg,
			GH:        fakeGH,
			Workspace: ws,
			Agent:     ag,
			VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
				return execx.Result{ExitCode: 1}, errors.New("still failing")
			},
		}

		if err := w.Run(context.Background()); err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if !gh.HasLabel(fakeGH.issues[11], "auto-sync-failed") || gh.HasLabel(fakeGH.issues[11], "auto-sync-running") {
			t.Fatalf("expected auto-sync-failed label, got %+v", fakeGH.issues[11].Labels)
		}
		if !ws.cleaned[11] || len(fakeGH.prs) != 0 {
			t.Fatalf("expected cleanup and no PR on verify failure")
		}
	})
}

func TestBaselineVerifyFailureStopsBeforeTheAgent(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	p := cfg.Profiles["general"]
	p.VerifyCommands = []string{"pnpm run vps:check"}
	cfg.Profiles["general"] = p

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{Number: 12, Title: "Baseline is broken", Labels: []gh.Label{{Name: "agent-task"}}})
	ws := newFakeWorkspace(t.TempDir())
	clearInRepoConfig(ws)
	ag := &fakeAgent{}

	var verifyCalls []string
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, script string, _ execx.Options) (execx.Result, error) {
			verifyCalls = append(verifyCalls, script)
			return execx.Result{ExitCode: 1}, errors.New("exit status 1")
		},
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(ag.calls) != 0 {
		t.Fatalf("agent calls = %d, want none after a baseline verify failure", len(ag.calls))
	}
	if len(verifyCalls) != 1 || verifyCalls[0] != "pnpm run vps:check" {
		t.Fatalf("verify calls = %v, want the baseline verify command only", verifyCalls)
	}
	if !gh.HasLabel(fakeGH.issues[12], "auto-sync-failed") || gh.HasLabel(fakeGH.issues[12], "auto-sync-running") {
		t.Fatalf("labels = %+v, want auto-sync-failed only", fakeGH.issues[12].Labels)
	}
	if ws.committed[12] || len(fakeGH.prs) != 0 {
		t.Fatalf("baseline failure must not commit or open a PR (committed=%v prs=%d)", ws.committed[12], len(fakeGH.prs))
	}
}

func TestCanceledContextStillMarksFailed(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{Number: 77, Title: "Interrupted task", Labels: []gh.Label{{Name: "agent-task"}}})
	ws := newFakeWorkspace(t.TempDir())

	ctx, cancel := context.WithCancel(context.Background())
	ag := &fakeAgent{
		handler: func(_ int, _ agentCall) (execx.Result, error) {
			cancel()
			return execx.Result{}, context.Canceled
		},
	}

	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
	}

	err := w.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	if !gh.HasLabel(fakeGH.issues[77], "auto-sync-failed") || gh.HasLabel(fakeGH.issues[77], "auto-sync-running") {
		t.Fatalf("canceled task stayed running: %+v", fakeGH.issues[77].Labels)
	}
	if !ws.cleaned[77] {
		t.Fatal("expected worktree cleanup on canceled context")
	}
}

func TestRecoverStaleRunningIssue(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	started := now.Add(-4 * time.Hour).Format(time.RFC3339)

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 99,
		Title:  "Stuck task",
		Body:   fmt.Sprintf("Something\n\n<!-- dsh-task {\"profile\":\"general\",\"startedAt\":%q} -->", started),
		Labels: []gh.Label{{Name: "auto-sync-running"}},
	})
	ws := newFakeWorkspace(t.TempDir())

	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     &fakeAgent{},
		Now:       func() time.Time { return now },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !gh.HasLabel(fakeGH.issues[99], "auto-sync-failed") || gh.HasLabel(fakeGH.issues[99], "auto-sync-running") {
		t.Fatalf("stale running issue not recovered: %+v", fakeGH.issues[99].Labels)
	}
	if !ws.cleaned[99] || len(fakeGH.comments[99]) == 0 {
		t.Fatalf("expected stale worktree cleanup and recovery comment")
	}
}

type recordingNotifier struct {
	mu     sync.Mutex
	events []notify.Event
}

func (n *recordingNotifier) Notify(_ context.Context, event notify.Event) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, event)
	return nil
}

func TestWorkerEmitsNotifications(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 1,
		Title:  "Needs decision",
		Labels: []gh.Label{{Name: "agent-task"}},
	})
	fakeGH.addIssue(gh.Issue{
		Number: 2,
		Title:  "Fails",
		Labels: []gh.Label{{Name: "agent-task"}},
	})
	fakeGH.addIssue(gh.Issue{
		Number: 3,
		Title:  "Succeeds",
		Labels: []gh.Label{{Name: "agent-task"}},
	})
	fakeGH.addIssue(gh.Issue{
		Number: 4,
		Title:  "Stale",
		Body:   fmt.Sprintf("<!-- dsh-task {\"profile\":\"general\",\"startedAt\":%q} -->", now.Add(-5*time.Hour).Format(time.RFC3339)),
		Labels: []gh.Label{{Name: "auto-sync-running"}},
	})

	ws := newFakeWorkspace(t.TempDir())
	ag := &fakeAgent{
		handler: func(_ int, call agentCall) (execx.Result, error) {
			switch {
			case strings.Contains(call.Prompt, "Issue: #1"):
				_ = os.WriteFile(filepath.Join(call.Options.Dir, ".dsh-decision.json"), []byte(`{
					"questions":[{"id":"q","question":"Choose A or B?","options":[{"label":"A"},{"label":"B"}]}]
				}`), 0o644)
				return execx.Result{}, nil
			case strings.Contains(call.Prompt, "Issue: #2"):
				return execx.Result{}, errors.New("agent crashed")
			default:
				return execx.Result{}, nil
			}
		},
	}
	notifier := &recordingNotifier{}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		Notifier:  notifier,
		Now:       func() time.Time { return now },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	gotTypes := make(map[string]bool)
	for _, ev := range notifier.events {
		gotTypes[ev.Type] = true
	}
	for _, want := range []string{notify.EventStaleRecovered, notify.EventNeedsHuman, notify.EventFailed, notify.EventDone} {
		if !gotTypes[want] {
			t.Fatalf("missing notification event %q; got %+v", want, notifier.events)
		}
	}
}

func TestDispatchWebhookIssueUnlocked(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{Number: 1, Title: "Closed", State: "CLOSED", Labels: []gh.Label{{Name: "agent-task"}}})
	fakeGH.addIssue(gh.Issue{Number: 2, Title: "Unlabeled", State: "OPEN"})
	fakeGH.addIssue(gh.Issue{Number: 3, Title: "Labeled", State: "OPEN", Labels: []gh.Label{{Name: "agent-task"}}})

	ws := newFakeWorkspace(t.TempDir())
	ag := &fakeAgent{}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
	}

	if err := w.DispatchWebhookIssueUnlocked(context.Background(), "acme/backend", 1); err != nil {
		t.Fatalf("closed issue dispatch error = %v", err)
	}
	if err := w.DispatchWebhookIssueUnlocked(context.Background(), "acme/backend", 2); err != nil {
		t.Fatalf("unlabeled issue dispatch error = %v", err)
	}
	if len(ag.calls) != 0 {
		t.Fatalf("expected closed/unlabeled issues to be ignored, got %d calls", len(ag.calls))
	}

	if err := w.DispatchWebhookIssueUnlocked(context.Background(), "acme/backend", 3); err != nil {
		t.Fatalf("labeled issue dispatch error = %v", err)
	}
	if len(ag.calls) == 0 || !gh.HasLabel(fakeGH.issues[3], "auto-sync-done") {
		t.Fatalf("expected issue #3 to complete, calls=%d labels=%+v", len(ag.calls), fakeGH.issues[3].Labels)
	}
}

func TestInvestigateModePostsReportWithoutPR(t *testing.T) {
	cfg, target := testTargetConfig(t)
	target.Routes = append(target.Routes, config.RouteConfig{Label: "investigate", Profile: "investigate"})
	cfg.Repos = []config.RepoTarget{target}

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 55,
		Title:  "Why does startup lag?",
		Labels: []gh.Label{{Name: "investigate"}},
		URL:    "https://github.com/acme/backend/issues/55",
	})
	ws := newFakeWorkspace(t.TempDir())
	ag := &fakeAgent{
		handler: func(_ int, call agentCall) (execx.Result, error) {
			if err := os.WriteFile(filepath.Join(call.Options.Dir, ".dsh-report.md"), []byte("### Root Cause\nSlow DB migration check on boot."), 0o644); err != nil {
				return execx.Result{}, err
			}
			return execx.Result{}, nil
		},
	}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !gh.HasLabel(fakeGH.issues[55], "auto-sync-done") {
		t.Fatalf("expected auto-sync-done label, got %+v", fakeGH.issues[55].Labels)
	}
	if len(fakeGH.prs) != 0 || ws.committed[55] || ws.pushed[55] != "" {
		t.Fatalf("investigate mode must not commit, push, or open PR: prs=%d committed=%v pushed=%q", len(fakeGH.prs), ws.committed[55], ws.pushed[55])
	}
	var foundReport bool
	for _, c := range fakeGH.comments[55] {
		if strings.Contains(c.Body, "自动排查结论") && strings.Contains(c.Body, "Slow DB migration check on boot.") {
			foundReport = true
		}
	}
	if !foundReport {
		t.Fatalf("expected investigation report comment, got %+v", fakeGH.comments[55])
	}
}

func TestLiveProgressCommentUpdates(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	progressOn := true
	cfg.ProgressComment = &progressOn

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 61,
		Title:  "Track progress live",
		Labels: []gh.Label{{Name: "agent-task"}},
	})
	ws := newFakeWorkspace(t.TempDir())
	ag := &fakeAgent{}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if fakeGH.updateCount == 0 {
		t.Fatal("expected live progress comment to be updated in place")
	}
	var progressComments int
	var finalProgressBody string
	for _, c := range fakeGH.comments[61] {
		if strings.Contains(c.Body, "<!-- dsh-progress -->") {
			progressComments++
			finalProgressBody = c.Body
		}
	}
	if progressComments != 1 {
		t.Fatalf("expected exactly 1 progress comment, got %d", progressComments)
	}
	if !strings.Contains(finalProgressBody, "`done`") {
		t.Fatalf("expected final progress status to be done, got:\n%s", finalProgressBody)
	}
}

func TestPRFeedbackLoopAndIdempotency(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.openPRs = []gh.PullRequest{
		{
			Number:      101,
			URL:         "https://github.com/acme/backend/pull/101",
			Title:       "Fix bug #42",
			Body:        "Closes #42\n\n<!-- dsh-pr {\"issue\":42,\"profile\":\"general\"} -->",
			HeadRefName: "auto/issue-42",
			BaseRefName: "main",
			State:       "OPEN",
			IsDraft:     true,
		},
	}
	now := time.Now().UTC()
	fakeGH.reviews[101] = []gh.PRReview{
		{
			User:              gh.User{Login: "maintainer"},
			AuthorAssociation: "OWNER",
			State:             "CHANGES_REQUESTED",
			Body:              "Please add a nil check in Parse.",
			SubmittedAt:       now.Add(-10 * time.Minute).Format(time.RFC3339),
		},
	}
	fakeGH.reviewComments[101] = []gh.PRReviewComment{
		{
			User:              gh.User{Login: "maintainer"},
			AuthorAssociation: "MEMBER",
			Path:              "pkg/parse.go",
			Line:              44,
			Body:              "Handle empty string here.",
			CreatedAt:         now.Add(-9 * time.Minute).Format(time.RFC3339),
		},
	}

	ws := newFakeWorkspace(t.TempDir())
	ag := &fakeAgent{}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
	}

	if err := w.DispatchWebhookPRUnlocked(context.Background(), "acme/backend", 101); err != nil {
		t.Fatalf("first DispatchWebhookPRUnlocked() error = %v", err)
	}
	if len(ag.calls) == 0 || !strings.Contains(ag.calls[0].Prompt, "Handle empty string here.") {
		t.Fatalf("expected PR feedback prompt with inline comment, got calls=%+v", ag.calls)
	}
	if ws.prPushed[101] != "auto/issue-42" || !ws.prCleaned[101] {
		t.Fatalf("expected PR branch push and cleanup, pushed=%q cleaned=%v", ws.prPushed[101], ws.prCleaned[101])
	}
	var handledFound bool
	for _, c := range fakeGH.comments[101] {
		if strings.Contains(c.Body, "<!-- dsh-pr-handled -->") {
			handledFound = true
		}
	}
	if !handledFound {
		t.Fatalf("expected <!-- dsh-pr-handled --> marker comment on PR, got %+v", fakeGH.comments[101])
	}

	callsBefore := len(ag.calls)
	if err := w.DispatchWebhookPRUnlocked(context.Background(), "acme/backend", 101); err != nil {
		t.Fatalf("second DispatchWebhookPRUnlocked() error = %v", err)
	}
	if len(ag.calls) != callsBefore {
		t.Fatalf("expected idempotent second PR dispatch with 0 new calls, got %d -> %d", callsBefore, len(ag.calls))
	}
}

func TestConcurrentRunSweepPool(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	cfg.MaxConcurrency = 2
	cfg.MaxIssuesPerRun = 5
	falseVal := false
	cfg.ProgressComment = &falseVal

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{Number: 1, Title: "First", Labels: []gh.Label{{Name: "agent-task"}}})
	fakeGH.addIssue(gh.Issue{Number: 2, Title: "Second", Labels: []gh.Label{{Name: "agent-task"}}})

	var active atomic.Int32
	var maxSeen atomic.Int32
	bothEntered := make(chan struct{})
	var closeOnce sync.Once

	ag := &fakeAgent{
		handler: func(_ int, _ agentCall) (execx.Result, error) {
			cur := active.Add(1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= 2 {
				closeOnce.Do(func() { close(bothEntered) })
			}
			select {
			case <-bothEntered:
			case <-time.After(2 * time.Second):
				active.Add(-1)
				return execx.Result{}, errors.New("timed out waiting for concurrent worker entry")
			}
			active.Add(-1)
			return execx.Result{}, nil
		},
	}

	ws := newFakeWorkspace(t.TempDir())
	setInRepoConfig(ws, `{"verify_commands":["go build ./..."]}`)
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
			return execx.Result{ExitCode: 0}, nil
		},
	}
	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if maxSeen.Load() < 2 {
		t.Fatalf("expected maxSeen concurrency >= 2, got %d", maxSeen.Load())
	}
	if !gh.HasLabel(fakeGH.issues[1], "auto-sync-done") || !gh.HasLabel(fakeGH.issues[2], "auto-sync-done") {
		t.Fatalf("expected both issues done: #1=%+v #2=%+v", fakeGH.issues[1].Labels, fakeGH.issues[2].Labels)
	}
}

func TestLeaseHeldElsewhereSkipsTheIssue(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 91,
		Title:  "Warm the cache",
		Body:   "Warm the cache on boot.",
		Labels: []gh.Label{{Name: "agent-task"}},
		URL:    "https://github.com/acme/backend/issues/91",
	})

	ws := newFakeWorkspace(t.TempDir())
	ws.leaseHeld = true
	ag := &fakeAgent{}

	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		Now:       func() time.Time { return time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC) },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(ag.calls) != 0 {
		t.Fatalf("the agent ran %d time(s) for an issue another host leases", len(ag.calls))
	}
	if !gh.HasLabel(fakeGH.issues[91], "agent-task") {
		t.Fatalf("labels = %v, want the pending label untouched", fakeGH.issues[91].Labels)
	}
	if got := ws.pushed[91]; got != "" {
		t.Fatalf("pushed branch %q without holding the lease", got)
	}
}

func TestLeaseIsReleasedWhenTheTaskFinishes(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 92,
		Title:  "Warm the cache",
		Body:   "Warm the cache on boot.",
		Labels: []gh.Label{{Name: "agent-task"}},
		URL:    "https://github.com/acme/backend/issues/92",
	})

	ws := newFakeWorkspace(t.TempDir())
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     &fakeAgent{},
		Now:       func() time.Time { return time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC) },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !gh.HasLabel(fakeGH.issues[92], "auto-sync-done") {
		t.Fatalf("labels = %v, want done", fakeGH.issues[92].Labels)
	}
	ws.mu.Lock()
	held := len(ws.leases)
	ws.mu.Unlock()
	if held != 0 {
		t.Fatalf("%d lease(s) still held after the task finished, so the deadline is the only release", held)
	}
}

func TestLeaseIsReleasedWhenTheTaskFails(t *testing.T) {
	cfg, _ := testTargetConfig(t)
	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: 93,
		Title:  "Warm the cache",
		Body:   "Warm the cache on boot.",
		Labels: []gh.Label{{Name: "agent-task"}},
		URL:    "https://github.com/acme/backend/issues/93",
	})

	ws := newFakeWorkspace(t.TempDir())
	ws.setupHook = nil
	clearInRepoConfig(ws)
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     &fakeAgent{},
		Now:       func() time.Time { return time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC) },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !gh.HasLabel(fakeGH.issues[93], "auto-sync-failed") {
		t.Fatalf("labels = %v, want failed", fakeGH.issues[93].Labels)
	}
	ws.mu.Lock()
	held := len(ws.leases)
	ws.mu.Unlock()
	if held != 0 {
		t.Fatalf("%d lease(s) survived a failed task, so another host waits for the deadline", held)
	}
}

func (a *fakeAgent) Usage(output string) (runlog.Usage, bool) {
	return runlog.Usage{}, false
}
