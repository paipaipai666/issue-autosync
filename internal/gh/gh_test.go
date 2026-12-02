package gh

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type recordedGHCall struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
}

func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_GH_HELPER") == "1" {
		runFakeGHHelper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runFakeGHHelper() {
	stdinBytes, _ := io.ReadAll(os.Stdin)
	if recordFile := os.Getenv("GH_HELPER_RECORD_FILE"); recordFile != "" {
		payload, _ := json.Marshal(recordedGHCall{
			Args:  os.Args[1:],
			Stdin: string(stdinBytes),
		})
		_ = os.WriteFile(recordFile, payload, 0o600)
	}
	if countFile := os.Getenv("GH_HELPER_COUNTER_FILE"); countFile != "" {
		raw, _ := os.ReadFile(countFile)
		count, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		count++
		_ = os.WriteFile(countFile, []byte(strconv.Itoa(count)), 0o600)
		failUntil, _ := strconv.Atoi(os.Getenv("GH_HELPER_FAIL_UNTIL"))
		if count <= failUntil {
			_, _ = fmt.Fprint(os.Stderr, os.Getenv("GH_HELPER_STDERR"))
			os.Exit(1)
		}
	}
	_, _ = fmt.Fprint(os.Stdout, os.Getenv("GH_HELPER_STDOUT"))
}

func TestCommentsPaginateSlurp(t *testing.T) {
	recordFile := filepath.Join(t.TempDir(), "call.json")
	t.Setenv("GO_WANT_GH_HELPER", "1")
	t.Setenv("GH_HELPER_RECORD_FILE", recordFile)
	t.Setenv("GH_HELPER_STDOUT", `[
		[{"body":"page1-a","author_association":"OWNER"}],
		[{"body":"page2-a","author_association":"MEMBER"},{"body":"page2-b","author_association":"CONTRIBUTOR"}]
	]`)

	client := New("owner/repo", os.Args[0], false, nil)
	comments, err := client.Comments(context.Background(), 42)
	if err != nil {
		t.Fatalf("Comments() error = %v", err)
	}
	if len(comments) != 3 || comments[0].Body != "page1-a" || comments[2].Body != "page2-b" {
		t.Fatalf("unexpected comments: %+v", comments)
	}

	raw, err := os.ReadFile(recordFile)
	if err != nil {
		t.Fatal(err)
	}
	var rec recordedGHCall
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(rec.Args, " ")
	if !strings.Contains(joined, "--paginate") || !strings.Contains(joined, "--slurp") {
		t.Fatalf("expected --paginate --slurp in args, got %#v", rec.Args)
	}
}

func TestCommentAndPRUseStdinBodyFile(t *testing.T) {
	recordFile := filepath.Join(t.TempDir(), "call.json")
	t.Setenv("GO_WANT_GH_HELPER", "1")
	t.Setenv("GH_HELPER_RECORD_FILE", recordFile)
	t.Setenv("GH_HELPER_STDOUT", "https://github.com/owner/repo/pull/99\n")

	client := New("owner/repo", os.Args[0], false, nil)
	if err := client.Comment(context.Background(), 7, "hello maintainer"); err != nil {
		t.Fatalf("Comment() error = %v", err)
	}
	rec := readRecordedCall(t, recordFile)
	if !hasArgsPair(rec.Args, "--body-file", "-") || hasArg(rec.Args, "--body") {
		t.Fatalf("Comment() should use --body-file -, got %#v", rec.Args)
	}
	if !strings.Contains(rec.Stdin, "hello maintainer") || !strings.Contains(rec.Stdin, "<!-- dsh-worker -->") {
		t.Fatalf("unexpected Comment() stdin: %q", rec.Stdin)
	}

	if err := client.EditIssueBody(context.Background(), 7, "updated body"); err != nil {
		t.Fatalf("EditIssueBody() error = %v", err)
	}
	rec = readRecordedCall(t, recordFile)
	if !hasArgsPair(rec.Args, "--body-file", "-") || rec.Stdin != "updated body" {
		t.Fatalf("EditIssueBody() call mismatch: %+v", rec)
	}

	pr, err := client.CreateDraftPR(context.Background(), "main", "auto/issue-7", "Fix #7", "PR body content")
	if err != nil {
		t.Fatalf("CreateDraftPR() error = %v", err)
	}
	if pr.Number != 99 {
		t.Fatalf("pr.Number = %d, want 99", pr.Number)
	}
	rec = readRecordedCall(t, recordFile)
	if !hasArgsPair(rec.Args, "--body-file", "-") || rec.Stdin != "PR body content" {
		t.Fatalf("CreateDraftPR() call mismatch: %+v", rec)
	}
}

func TestIssueAuthorAssociationAndForRepo(t *testing.T) {
	recordFile := filepath.Join(t.TempDir(), "call.json")
	t.Setenv("GO_WANT_GH_HELPER", "1")
	t.Setenv("GH_HELPER_RECORD_FILE", recordFile)
	t.Setenv("GH_HELPER_STDOUT", `{"author_association":"MEMBER"}`)

	base := New("owner/one", os.Args[0], false, nil)
	other := base.ForRepo("owner/two")
	assoc, err := other.IssueAuthorAssociation(context.Background(), 11)
	if err != nil {
		t.Fatalf("IssueAuthorAssociation() error = %v", err)
	}
	if assoc != "MEMBER" {
		t.Fatalf("assoc = %q, want MEMBER", assoc)
	}
	rec := readRecordedCall(t, recordFile)
	if !hasArg(rec.Args, "repos/owner/two/issues/11") {
		t.Fatalf("expected owner/two endpoint, got %#v", rec.Args)
	}
}

func readRecordedCall(t *testing.T, path string) recordedGHCall {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec recordedGHCall
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func hasArg(args []string, want string) bool {
	for _, item := range args {
		if item == want {
			return true
		}
	}
	return false
}

func hasArgsPair(args []string, first, second string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == first && args[i+1] == second {
			return true
		}
	}
	return false
}

func TestTransientRetrySucceeds(t *testing.T) {
	countFile := filepath.Join(t.TempDir(), "count.txt")
	t.Setenv("GO_WANT_GH_HELPER", "1")
	t.Setenv("GH_HELPER_COUNTER_FILE", countFile)
	t.Setenv("GH_HELPER_FAIL_UNTIL", "2")
	t.Setenv("GH_HELPER_STDERR", "HTTP 503 Service Unavailable")
	t.Setenv("GH_HELPER_STDOUT", `[{"number":7,"title":"Recovered"}]`)

	client := New("owner/repo", os.Args[0], false, nil)
	client.RetryDelay = time.Millisecond
	issues, err := client.ListIssues(context.Background(), "agent-task")
	if err != nil {
		t.Fatalf("ListIssues() error = %v", err)
	}
	if len(issues) != 1 || issues[0].Number != 7 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	raw, _ := os.ReadFile(countFile)
	if strings.TrimSpace(string(raw)) != "3" {
		t.Fatalf("attempts = %q, want 3", strings.TrimSpace(string(raw)))
	}
}

func TestPermanentErrorDoesNotRetry(t *testing.T) {
	countFile := filepath.Join(t.TempDir(), "count.txt")
	t.Setenv("GO_WANT_GH_HELPER", "1")
	t.Setenv("GH_HELPER_COUNTER_FILE", countFile)
	t.Setenv("GH_HELPER_FAIL_UNTIL", "5")
	t.Setenv("GH_HELPER_STDERR", "GraphQL: Could not resolve to an Issue")

	client := New("owner/repo", os.Args[0], false, nil)
	client.RetryDelay = time.Millisecond
	if _, err := client.ViewIssue(context.Background(), 99); err == nil {
		t.Fatal("expected error for missing issue")
	}
	raw, _ := os.ReadFile(countFile)
	if strings.TrimSpace(string(raw)) != "1" {
		t.Fatalf("permanent error should not retry, attempts = %q", strings.TrimSpace(string(raw)))
	}
}

func TestCommentLifecycleAndPRQueries(t *testing.T) {
	recordFile := filepath.Join(t.TempDir(), "call.json")
	t.Setenv("GO_WANT_GH_HELPER", "1")
	t.Setenv("GH_HELPER_RECORD_FILE", recordFile)

	client := New("owner/repo", os.Args[0], false, nil)

	t.Setenv("GH_HELPER_STDOUT", `{"id":55123}`)
	id, err := client.CreateCommentWithID(context.Background(), 9, "Starting")
	if err != nil || id != 55123 {
		t.Fatalf("CreateCommentWithID() = %d, %v", id, err)
	}
	rec := readRecordedCall(t, recordFile)
	if !hasArg(rec.Args, "POST") || !strings.Contains(rec.Stdin, "<!-- dsh-worker -->") {
		t.Fatalf("unexpected CreateCommentWithID call: %+v", rec)
	}

	t.Setenv("GH_HELPER_STDOUT", `{}`)
	if err := client.UpdateComment(context.Background(), 55123, "Updated"); err != nil {
		t.Fatalf("UpdateComment() error = %v", err)
	}
	rec = readRecordedCall(t, recordFile)
	if !hasArg(rec.Args, "PATCH") || !hasArg(rec.Args, "repos/owner/repo/issues/comments/55123") {
		t.Fatalf("unexpected UpdateComment call: %+v", rec)
	}

	t.Setenv("GH_HELPER_STDOUT", `[[{"id":1,"state":"CHANGES_REQUESTED","body":"fix bug","author_association":"OWNER"}]]`)
	reviews, err := client.PRReviews(context.Background(), 10)
	if err != nil || len(reviews) != 1 || reviews[0].State != "CHANGES_REQUESTED" {
		t.Fatalf("PRReviews() = %+v, %v", reviews, err)
	}

	t.Setenv("GH_HELPER_STDOUT", `[[{"id":2,"path":"main.go","line":12,"body":"rename","author_association":"MEMBER"}]]`)
	inline, err := client.PRReviewComments(context.Background(), 10)
	if err != nil || len(inline) != 1 || inline[0].Path != "main.go" || inline[0].Line != 12 {
		t.Fatalf("PRReviewComments() = %+v, %v", inline, err)
	}

	t.Setenv("GH_HELPER_STDOUT", `[{"number":10,"headRefName":"auto/issue-4","baseRefName":"main","state":"OPEN","isDraft":true}]`)
	prs, err := client.ListOpenPRs(context.Background())
	if err != nil || len(prs) != 1 || prs[0].HeadRefName != "auto/issue-4" {
		t.Fatalf("ListOpenPRs() = %+v, %v", prs, err)
	}
}

func TestMergePRFencesTheReviewedHeadCommit(t *testing.T) {
	recordFile := filepath.Join(t.TempDir(), "call.json")
	t.Setenv("GO_WANT_GH_HELPER", "1")
	t.Setenv("GH_HELPER_RECORD_FILE", recordFile)
	t.Setenv("GH_HELPER_STDOUT", "")

	client := New("owner/repo", os.Args[0], false, nil)
	sha := strings.Repeat("a", 40)
	if err := client.MergePR(context.Background(), 7, sha, "squash"); err != nil {
		t.Fatalf("MergePR() error = %v", err)
	}
	rec := readRecordedCall(t, recordFile)
	joined := strings.Join(rec.Args, " ")
	for _, want := range []string{"pr merge 7", "--repo owner/repo", "--squash", "--match-head-commit " + sha} {
		if !strings.Contains(joined, want) {
			t.Fatalf("MergePR args %q missing %q", joined, want)
		}
	}
	if strings.Contains(joined, "--admin") {
		t.Fatalf("MergePR must never bypass branch protection: %q", joined)
	}
}

func TestMergePRRejectsAnUnknownMethod(t *testing.T) {
	client := New("owner/repo", "gh", false, nil)
	if err := client.MergePR(context.Background(), 7, strings.Repeat("a", 40), "octopus"); err == nil {
		t.Fatal("MergePR accepted an unsupported merge method")
	}
}

func TestLatestCheckRunsKeepsTheNewestRunPerName(t *testing.T) {
	runs := latestCheckRuns([]CheckRun{
		{ID: 1, Name: "Check (Linux)", Conclusion: "cancelled"},
		{ID: 2, Name: "Check (Linux)", Conclusion: "success"},
		{ID: 3, Name: "Gate surface", Conclusion: "failure"},
		{ID: 4, Name: "Gate surface", Conclusion: "cancelled"},
	})
	if len(runs) != 2 {
		t.Fatalf("latestCheckRuns() = %+v, want two names", runs)
	}
	if runs[0].Conclusion != "success" {
		t.Fatalf("Check (Linux) = %q, want the newer success", runs[0].Conclusion)
	}
	if runs[1].Conclusion != "cancelled" {
		t.Fatalf("Gate surface = %q, want the newer cancelled run", runs[1].Conclusion)
	}
}

func TestCheckRunsDeduplicatesSupersededRuns(t *testing.T) {
	t.Setenv("GO_WANT_GH_HELPER", "1")
	t.Setenv("GH_HELPER_STDOUT", `{"check_runs":[
		{"id":1,"name":"Check","status":"completed","conclusion":"cancelled"},
		{"id":2,"name":"Check","status":"completed","conclusion":"success"}
	]}`)
	client := New("owner/repo", os.Args[0], false, nil)
	runs, err := client.CheckRuns(context.Background(), "abc")
	if err != nil {
		t.Fatalf("CheckRuns() error = %v", err)
	}
	if len(runs) != 1 || runs[0].ID != 2 || runs[0].Conclusion != "success" {
		t.Fatalf("CheckRuns() = %+v, want only the newer success", runs)
	}
}
