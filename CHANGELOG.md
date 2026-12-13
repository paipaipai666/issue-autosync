# Changelog

## Unreleased

### Added

- Configurable risk engine (`internal/risk`) and worker-published `Gate surface`/`DSH review` checks. A repository supplies `.github/risk-policy.json` with path classes, thresholds, protected paths, signals, and exempt rules; the worker reads it from the base branch, computes the lane, and publishes the check through the repository's `issue-autosync-check` dispatch workflow. Historical pstack changes calibrate the default thresholds, and label changes (for example `gate-approved`) refresh the check.

### Changed

- The DSH upgrade profiles point CI at `scripts/dsh-version.mjs` and keep `.github/workflows` closed; the agent no longer tries to edit the CI pin.

## 0.7.0

### Added

- Channel-aware automerge. `automerge.allowed_channels` defaults to `stable` and `rc`; `alpha` is rejected at load time and never merged. A channel change, including `rc -> stable` and `alpha -> rc`, requires a human even when the version delta is a patch. The draft PR records `channel` and `previous_channel` in its hidden metadata.
- `dsh-upgrade-auto` profile: the DSH upgrade pipeline without the approval node, for rc patches the merge pipeline may land. `dsh-upgrade` and `dsh-upgrade-auto` now state the rc-only baseline. A minor or major delta still fails the automerge risk gate.
- `dsh-bugfix` profile: reproduce, add a regression test, keep `package.json`, `pnpm-workspace.yaml`, `.github/workflows/`, and the audit lock closed, run `vps:check`, and open a draft PR that closes the issue.
- The worker copies the issue's `automerge` label to the PR it opens, so the opt-in is recorded once on the issue.

### Changed

- A `risk:` label can raise the version-delta tier but can no longer lower it. `risk:patch` on a major version change stays major; `risk:major` on a patch change is still major.

## Unreleased

### Changed

- The `dsh-upgrade` and `dsh-upgrade-auto` instructions point CI at `scripts/dsh-version.mjs` and keep `.github/workflows` closed; the agent no longer tries to edit the CI pin.

### Added

- Read-only web panel on `serve` at `/panel`: overview (queue, workers, today's tokens, a 14-day token chart, status split), run history, run detail with step timeline and log tails, and a workflow graph per repo route. It is disabled by default and requires `AUTOSYNC_PANEL_USER`, `AUTOSYNC_PANEL_PASSWORD_HASH` (generate with `issue-autosync panel-passwd`), and `AUTOSYNC_PANEL_SECRET`; login is PBKDF2-verified, rate-limited per address, and the session cookie is HMAC-signed.
- Run history in `log_dir/runs/YYYY-MM-DD.jsonl` (append-only, 30-day default retention): one event per run, step, and reported token usage. A run without a finish event shows as `interrupted`.
- The `pi` adapter runs with `--mode json` and reports token usage per message. The `dsh` adapter reads the usage block on `status`/`step_end` events (`inputTokens`, `outputTokens`, `totalTokens`, `cacheReadTokens`, with `totalTokens` cumulative), verified against dsh 0.2.2-rc.5 production logs. Token totals appear only when the agent reports them.
- Overview charts: daily token usage for the last 14 days, and the run status split as a stacked bar plus legend. Workflow page: average step duration per node with the slowest node accented. All charts are server-rendered SVG/HTML.
- `issue-autosync panel-passwd` prints an `AUTOSYNC_PANEL_PASSWORD_HASH` line for the env file.

### Changed

- The workflow executor passes each node's path to its runtime, so recorded steps name their position (`repair/gate`) and attempt.
- Built-in node expansion moved to `internal/effective`, shared by the worker and the panel so a displayed workflow matches the one that runs.

## 0.6.0

### Added

- Per-repository `automerge` pipeline with `off` (default), `observe`, and `enforce` modes. It only considers worker-created pull requests carrying the opt-in `require_label`, at or below `max_risk` (`patch` by default; `major` is rejected at load time), within the file, line, and `forbidden_paths` limits. It refuses forks, a different base branch, a maintainer `CHANGES_REQUESTED` review, a linked issue that is still running, pending or failed check runs, and unhandled maintainer review comments.
- The merge review runs in a fresh worktree at the pull request's `headRefOid`, re-runs the profile's `verify_commands` (unless `recheck: false`), and audits the committed diff with one agent using the existing `<findings>` contract. High and medium findings block; low findings are posted; unreadable findings and a reviewer that edits the tree block.
- `gh pr merge --<method> --match-head-commit <sha>` is the final fence. A push between review and merge makes GitHub reject the merge. The worker never passes `--admin`.
- The verdict is recorded per head commit as `<!-- dsh-merge sha=<sha> verdict=<...> -->`, so a new commit re-reviews and an unchanged commit is not reviewed twice. PR labels `auto-merge-blocked` and `auto-merged` mirror the outcome.
- `serve` handles `pull_request` and `check_suite` webhooks; the sweep lists open PRs with the opt-in label, so timer-only deployments work without new webhooks.
- `doctor` checks the opt-in label, the repository's merge method, and branch protection. A required approving review is a hard failure for `enforce`, because the worker's token is the PR author and GitHub does not allow self-approval.
- The draft PR body stores the risk tier in `<!-- dsh-pr ... -->` metadata; `metadata.ParsePRRisk` also reads the visible `- Risk:` line from older PRs.

## 0.5.10

### Fixed

- A `<findings>` block the worker could not read was rendered as `- **unspecified**` entries and passed to `apply-review` as if it were a review. The parser now accepts bold or backticked keys, `-`/`*`/`+`/numbered bullets, and both "one bullet per finding" and "one bullet per field" shapes; an entry without a `claim` is dropped, `file` loses its backticks, and a block with nothing readable returns "not a review".
- A narrow reviewer whose output contains no readable findings fails the task with `narrow review node "<id>" printed no readable findings; a review the worker cannot read did not happen`, instead of being logged as a warning and skipped. This is the silent-pass path the review split exists to close.

### Changed

- The PR body lists review findings only when they carry a claim, so an unreadable reviewer can no longer produce empty `**unspecified**` rows.

## 0.5.9

### Added

- `AUTOSYNC_GATES` selects `enforce` (default), `observe`, or `off` for the engine gates added in 0.5.7 and 0.5.8. In `observe` a gate posts what it would have blocked and lets the task continue, so a new gate can be watched before it starts blocking; an unknown value is rejected at load time instead of silently disabling the gate.

## 0.5.8

### Added

- Every task now carries a risk tier -- `patch`, `minor`, or `major` -- taken from a `risk:` label when present, otherwise from the `dsh-task` metadata's `current` → `latest` delta, otherwise `patch`. A `major` task is refused before the agent starts unless its workflow declares an `approval` node; the refusal says which profile has none. The tier is stated in the draft PR body as `- Risk: <tier>`.
- Built-in `dsh-upgrade` profile: implement, a self-healing `pnpm run vps:check` gate, the three narrow reviewers plus `apply-review`, and an `approval` node before landing.

### Changed

- `version.Delta` names the size of a version change, and `workflow.HasApproval` reports whether a workflow can stop for a human, including an approval nested inside a loop.

## 0.5.7

### Changed

- The review pass is now three narrow reviewers with one focus each — `runtime` (dependency and runtime drift), `port` (generated tree and port layer), and `evidence` (whether the recorded gates actually prove the change) — followed by an `apply-review` node that applies what they reported. One reviewer that both judges and fixes shares its own blind spots and spends one context on everything; three readers with disjoint checklists and no write access no longer do.
- A review node may set `focus` (`preset: review` only) to run one of those checklists. An unknown focus, a focus on any other preset, and `focus` combined with a custom `prompt` are rejected at load time.
- Findings are printed as a single `<findings>` block with `severity`/`file`/`claim`/`proof`, stored under `<log_dir>/findings/` with mode `0600` outside the repository, passed to `apply-review`, and listed by severity in the draft PR body. `<findings>none</findings>` is the clean answer; a missing block is logged as a warning and is not treated as approval.

### Security

- A focus node's tree digest must be unchanged across the run. A reviewer that edits, creates, or deletes a file now fails the task with `narrow review node "<id>" changed the working tree; reviewers report findings instead of editing` and no pull request is opened, so "report only" is a property of the engine rather than a sentence in the prompt.

## 0.5.6

### Security

- The in-repo governance file (`.github/issue-autosync.jsonc`) is now read from `origin/<base_branch>` instead of the worktree. A task could previously add that file to its own pull request with `"verify_commands": ["true"]` and land behind a gate that can only pass; the worktree copy is now ignored and logged, and only a config already merged to the base branch can change the gate. See the README section "In-repo overrides".

## 0.5.5

### Fixed

- A fenced push advanced the lease ref, so the sha the worker held went stale and releasing the claim was rejected with stale info; the claim then stayed in place until its TTL expired. The fence now pushes the sha it already holds, which is up to date while the lease is ours and a non-fast-forward once it is not.

## 0.5.4

### Fixed

- The worker opened the draft PR only after polling CI, but most workflows start on `pull_request`, so a branch push triggered nothing and the poll burned the full `ci_wait_timeout` before the PR could exist. The PR is now created right after the push, and its body is rewritten with the check results once they settle.
- A branch that no workflow listens to no longer blocks: if no check run appears within `ci_no_checks_grace` (default `2m`), the worker records `no check runs appeared; nothing to verify remotely` and finishes instead of waiting out `ci_wait_timeout`.

## 0.5.3

### Added

- Profiles may declare their own `nodes` list, so the engineering process is configuration instead of a fixed six-stage pipeline. Four node types: `agent`, `run`, `approval`, `loop`; guards `when`; `on_failure`; and a required `on_exhausted` disposition (`proceed`/`pause`/`retry`/`fail`) for loops.
- `outcome` decides how a workflow lands: `draft_pr`, `report`, or `none`. `investigate` is now `outcome: report` expressed with nodes.
- `internal/workflow` validates a workflow before it runs: at least one `evidence: true` run for `draft_pr`, `approval` before landing, `session` references only point backwards at agent nodes, `retry` requires a maintainer reply, rollback commands may not touch the remote, static budget and nesting limits, and a `pi` agent rejects any stateful session.
- Per-node sessions are stored in the issue body as `nodes`; `pending` records where a paused workflow stopped. The legacy `session` field still works.
- `loop` exhaustion can run rollback commands, then pause, retry, proceed, or fail — a loop that hits its cap never exits silently.
- A paused workflow records its stop point in the issue body as `pending`, and the checkpoint is cleared once the run lands.
- A workflow declared with `nodes` satisfies the gate requirement through its own `run` node with `evidence: true`, not only through `verify_commands`.
- `approval` timeouts are rejected at load time: the field exists in the schema but nothing enforces it yet, and a knob that does nothing is worse than a missing one.

### Changed

- The built-in profiles are now compiled to the same node language, so `general`, `pstack-sync`, and `investigate` run through the interpreter instead of hard-coded stages. A profile that declares both `nodes` and `instructions` is rejected rather than resolved by precedence.
## 0.5.2

### Added

- Issues are claimed with a git ref (`refs/heads/auto/lease/issue-<n>`) instead of a label write. Creating the ref is atomic on the server, so a second worker on another host, or another process on the same host, is rejected before its agent runs. Labels remain the visible state, not the lock.
- `AcquireLease` takes over an expired lease with `--force-with-lease` against the sha it read, so only one taker wins a dead holder's issue.
- `PushBranchFenced` lands the task branch with an atomic push of the branch and a lease commit that descends from the held sha. A worker whose lease was taken over cannot write the branch at all.
- The lease is released when a task finishes, fails, or pauses for a decision; a release that fails falls back to the deadline.
- `AUTOSYNC_LEASE_TTL` (default `3h`, JSON `lease_ttl`) and `AUTOSYNC_WORKER_ID` (default `<hostname>-<pid>`, JSON `worker_id`).

### Changed

- The TLA+ model covers the lease: `LeaseClaim`, `LeaseTakeover`, `ExpireLease`, a fenced `Finish`/`Fail`/`AskDecision`, and the `LeaseMatchesRun` invariant. `Leased.cfg` passes on two hosts (5,963,285 states); `MultiHost.cfg` still shows why the label write alone is not enough.
## 0.5.1

### Behaviour changes

- A profile outside investigation mode with no `verify_commands` now fails the issue before the agent starts, instead of finishing `done` unverified. Existing deployments that never configured a gate will stop processing those tasks until one is set; see the upgrade note in `README.md`. This is the one change in this release that can break a working deployment.

### Added

- The draft PR body quotes each verification command with its exit code and output, replacing the bare `gate passed (N checks)` line, and the reviewer receives the same records as evidence to audit.
- After pushing, the worker polls GitHub Actions check runs (`ci_wait_timeout`, `ci_poll_interval`, disable with `poll_ci: false`). A failed run feeds `gh run view --log-failed` to the agent for exactly one repair round; an unresolved failure leaves the draft PR in place and moves the issue to `needs-human`.
- Task logs use a fixed `## Findings` format, and the worker injects an aggregate of recurring signatures into the review prompt. A signature seen at least twice must become a gate or an escalation, never a silent pass.
- `task-log-report` prints the aggregated signatures for a log directory.
- `model/` holds a TLA+ model of the label state machine with TLC checks wired into `make model`, `make model-teeth`, and `go test ./internal/model`.

### Changed

- Verification now runs before the review pass, and is re-run when the review edits files, so recorded evidence never describes a tree that no longer exists.
- `general` tasks require a gate supplied by the target repository, the host environment, or the profile; `investigate` remains gate-free by design.