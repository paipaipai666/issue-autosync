# Issue Automation

One worker turns labeled GitHub issues into agent-performed tasks, verifies the
result, and leaves a human the final decision. This glossary fixes the words a
reader needs to tell one execution apart from another.

## Language

**Task**:
The unit of work a labeled issue asks for, fixed by its profile.
_Avoid_: Job, ticket, request

**Run**:
One execution attempt of a Task, from claim to done, failure, or pause.
_Avoid_: Task, execution, attempt (as a noun for the whole thing)

**Profile**:
The named declaration of how a Task runs: its workflow and its policy.
_Avoid_: Mode, template, config

**Workflow**:
The ordered node list a Profile declares and a Run executes.
_Avoid_: Pipeline, flow

**Effective workflow**:
The node list a repo route will actually run, after built-in profiles are expanded; in-repo overrides may still change its commands at run time.
_Avoid_: Profile, config, template

**Node**:
One named element of a Workflow. Four kinds exist: agent, run, approval, loop.
_Avoid_: Stage, phase, task

**Step**:
One execution of a Node inside a Run, identified by its path and attempt.
A loop produces one Step per iteration of each node it contains.
_Avoid_: Turn, action, call

**Gate**:
A run Node whose evidence decides whether the Task may land.
_Avoid_: Check, validation, CI

**Lease**:
The claim that gives one Run exclusive ownership of an issue for a bounded time.
_Avoid_: Lock, claim (as a noun)

**Pending**:
The workflow position where a Run stopped to wait for a human.
_Avoid_: Blocked, waiting

**Interrupted run**:
A Run whose end was never recorded, because the process stopped before it finished.
_Avoid_: Stale run, dead run, crash

**Run log**:
The timestamped stream of one Run's worker and subprocess output.
_Avoid_: Console log, output

**Task log**:
The agent-written markdown record of findings worth keeping across Runs.
_Avoid_: Run log, report

**Findings**:
What a report-only review Node observed, with severity, file, claim, and proof.
_Avoid_: Review, comments, issues

**Token usage**:
The tokens an agent reports for a Step; absent when the agent reports none.
_Avoid_: Cost, spend, quota

**Panel**:
The read-only web view of Runs, Steps, logs, and Token usage.
_Avoid_: Dashboard, UI, console