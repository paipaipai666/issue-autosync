package worker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/logging"
)

type progressStage struct {
	Name    string
	Status  string // "pending", "active", "done", "failed", "skipped"
	Elapsed time.Duration
}

type progressTracker struct {
	gh          RepoGitHub
	issueNumber int
	repo        string
	profile     string
	branch      string
	commentID   int64
	startedAt   time.Time
	stageStart  time.Time
	stages      []progressStage
	current     int
	logger      *logging.Logger
	now         func() time.Time
}

func newProgressTracker(gh RepoGitHub, repo string, issueNumber int, profile, branch string, stageNames []string, logger *logging.Logger, nowFn func() time.Time) *progressTracker {
	if nowFn == nil {
		nowFn = time.Now
	}
	stages := make([]progressStage, len(stageNames))
	for i, name := range stageNames {
		stages[i] = progressStage{Name: name, Status: "pending"}
	}
	return &progressTracker{
		gh:          gh,
		issueNumber: issueNumber,
		repo:        repo,
		profile:     profile,
		branch:      branch,
		stages:      stages,
		current:     -1,
		logger:      logger,
		now:         nowFn,
	}
}

func (p *progressTracker) Start(ctx context.Context) {
	if p == nil || p.gh == nil || len(p.stages) == 0 {
		return
	}
	p.startedAt = p.now()
	p.stageStart = p.startedAt
	p.current = 0
	p.stages[0].Status = "active"

	id, err := p.gh.CreateCommentWithID(ctx, p.issueNumber, p.render("running", ""))
	if err != nil {
		if p.logger != nil {
			p.logger.Printf("warning: create progress comment for %s#%d: %v", p.repo, p.issueNumber, err)
		}
		return
	}
	p.commentID = id
}

func (p *progressTracker) Advance(ctx context.Context, stageName string) {
	if p == nil || p.commentID <= 0 {
		return
	}
	targetIdx := -1
	for i := range p.stages {
		if p.stages[i].Name == stageName {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		if p.logger != nil {
			p.logger.Printf("warning: progress stage %q is not in this profile's stage list; leaving the current stage active", stageName)
		}
		return
	}
	if targetIdx <= p.current {
		return
	}
	now := p.now()
	if p.current >= 0 && p.current < len(p.stages) {
		p.stages[p.current].Status = "done"
		p.stages[p.current].Elapsed = now.Sub(p.stageStart)
	}
	for i := p.current + 1; i < targetIdx; i++ {
		if p.stages[i].Status == "pending" {
			p.stages[i].Status = "skipped"
		}
	}
	p.current = targetIdx
	p.stages[targetIdx].Status = "active"
	p.stageStart = now
	p.patch(ctx, "running", "")
}

func (p *progressTracker) Finish(ctx context.Context, outcome, summary string) {
	if p == nil || p.commentID <= 0 {
		return
	}
	now := p.now()
	if p.current >= 0 && p.current < len(p.stages) {
		p.stages[p.current].Elapsed = now.Sub(p.stageStart)
		if outcome == "failed" {
			p.stages[p.current].Status = "failed"
		} else {
			p.stages[p.current].Status = "done"
		}
	}
	for i := p.current + 1; i < len(p.stages); i++ {
		if p.stages[i].Status == "pending" {
			p.stages[i].Status = "skipped"
		}
	}
	p.patch(ctx, outcome, summary)
}

func (p *progressTracker) patch(ctx context.Context, outcome, summary string) {
	patchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := p.gh.UpdateComment(patchCtx, p.commentID, p.render(outcome, summary)); err != nil && p.logger != nil {
		p.logger.Printf("warning: update progress comment %d: %v", p.commentID, err)
	}
}

func (p *progressTracker) render(outcome, summary string) string {
	var b strings.Builder
	b.WriteString("### 🤖 自动化任务进度\n\n")
	fmt.Fprintf(&b, "- **Profile**: `%s`\n", p.profile)
	if p.branch != "" {
		fmt.Fprintf(&b, "- **Branch**: `%s`\n", p.branch)
	}
	fmt.Fprintf(&b, "- **Status**: `%s` (elapsed %s)\n\n", outcome, p.now().Sub(p.startedAt).Round(time.Second))

	for _, st := range p.stages {
		icon := "⏳"
		switch st.Status {
		case "done":
			icon = "✅"
		case "active":
			icon = "🔄"
		case "failed":
			icon = "❌"
		case "skipped":
			icon = "⏭️"
		}
		if st.Elapsed > 0 {
			fmt.Fprintf(&b, "- %s %s (%s)\n", icon, st.Name, st.Elapsed.Round(time.Second))
		} else {
			fmt.Fprintf(&b, "- %s %s\n", icon, st.Name)
		}
	}
	if strings.TrimSpace(summary) != "" {
		fmt.Fprintf(&b, "\n> %s\n", strings.TrimSpace(summary))
	}
	b.WriteString("\n<!-- dsh-progress -->")
	return b.String()
}
