package worker

import (
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/logging"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
)

// runTracker writes one run's lifecycle into the run history. A run that
// returns before Done is recorded as failed: every early return after the claim
// is a failure, and silence would read as an interruption instead.
type runTracker struct {
	worker  *Worker
	logger  *logging.Logger
	id      string
	status  string
	pending string
}

func (worker *Worker) startRun(target config.RepoTarget, issue gh.Issue, profileName, risk, branch, logFile string, logger *logging.Logger) *runTracker {
	tracker := &runTracker{worker: worker, logger: logger, status: runlog.StatusFailed}
	if worker.RunLog == nil {
		return tracker
	}
	started := worker.now().UTC()
	tracker.id = runlog.NewID(target.Repo, issue.Number, started)
	event := runlog.Event{
		Type: runlog.EventRunStarted, ID: tracker.id, Time: started,
		Repo: target.Repo, Issue: issue.Number, Profile: profileName,
		Risk: risk, Branch: branch, Worker: worker.Config.WorkerID, LogFile: logFile,
	}
	if err := worker.RunLog.Write(event); err != nil {
		logger.Printf("warning: record run start: %v", err)
		tracker.id = ""
		return tracker
	}
	if worker.Live != nil {
		worker.Live.Start(runlog.LiveRun{
			ID: tracker.id, Repo: target.Repo, Issue: issue.Number,
			Profile: profileName, Started: started,
		})
	}
	return tracker
}

// Done records how the run ended. Statuses come from runlog.
func (tracker *runTracker) Done(status, pending string) {
	if tracker == nil || tracker.id == "" {
		return
	}
	tracker.status = status
	tracker.pending = pending
}

// Finish writes the run's end event and clears its live entry.
func (tracker *runTracker) Finish() {
	if tracker == nil || tracker.id == "" {
		return
	}
	if tracker.worker.Live != nil {
		tracker.worker.Live.Done(tracker.id)
	}
	if tracker.worker.RunLog == nil {
		return
	}
	finished := tracker.worker.now().UTC()
	event := runlog.Event{
		Type: runlog.EventRunFinished, ID: tracker.id, Time: finished,
		Finished: finished, Status: tracker.status, Pending: tracker.pending,
	}
	if err := tracker.worker.RunLog.Write(event); err != nil && tracker.logger != nil {
		tracker.logger.Printf("warning: record run finish: %v", err)
	}
}

func (tracker *runTracker) ID() string {
	if tracker == nil {
		return ""
	}
	return tracker.id
}

// LiveRuns exposes the in-process run registry to the serve panel.
func (worker *Worker) LiveRuns() *runlog.Live {
	return worker.Live
}
