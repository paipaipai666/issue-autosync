# Issue automation worker

`issue-autosync` is a small Go worker that turns labeled GitHub issues across multiple repositories into automated coding-agent tasks, runs an independent review pass plus deterministic verification gates, and opens draft pull requests. It never changes the base branch. It merges only when a repository explicitly enables the automerge pipeline, a pull request carries the opt-in label, and the exact reviewed head commit passes every gate.

## Why Go

- Single static binary. The VPS does not need a runtime installed for the worker.
- The worker is a process orchestrator, not a compute service. Go keeps its memory overhead small.
- `os/exec` and `encoding/json` cover the integration with `gh`, `git`, and the selected agent with zero third-party Go dependencies.
- The repository can be tested on Windows and cross-compiled for Linux.

## Agents

`AUTOSYNC_AGENT` (or `"agent"` in the JSONC config) selects the executor. The default is `dsh`; `pi` uses the Pi coding agent through `pi --print --no-session --approve`. Both adapters receive the task prompt as a command-line argument. DSH persists a session ID in the issue metadata so a maintainer reply can continue the same conversation; Pi runs stateless because Pi 1.5.2 session creation and resume hang in headless mode, so a Pi continuation gets the maintainer answer plus the existing isolated worktree state in a fresh prompt.

For Pi, install the CLI and select it in `/etc/issue-autosync.env`:

```bash
npm install -g --ignore-scripts @earendil-works/pi-coding-agent
AUTOSYNC_AGENT=pi
AUTOSYNC_PI_ARGS='--provider magpie --model workbuddy/deepseek-v4.1-flash'
```

When spawning any coding agent, the worker strips host GitHub/SSH credentials (`GH_TOKEN`, `GITHUB_TOKEN`, `SSH_AUTH_SOCK`, `AUTOSYNC_*`), points `GH_CONFIG_DIR` at an empty directory, and does not grant `.git` directory write access to `dsh`. Git commits, pushes, and GitHub API calls are performed solely by the Go worker.

## Multi-repo & Task Profiles

`issue-autosync` supports three task modes out of the box and can watch multiple repositories and label routes via a JSON/JSONC configuration file (`--config /etc/issue-autosync.jsonc` or `AUTOSYNC_CONFIG=/etc/issue-autosync.jsonc`):

- **`general` (built-in)**: handles ordinary bugfix/feature issues with no required `dsh-task` JSON block. Reads the issue title, body, and maintainer comments, runs the agent in an isolated per-issue `git worktree`, runs `verify_commands`, sends the diff to three narrow reviewers that only report, applies their findings, and creates a draft PR referencing `Closes #<number>`.
- **`pstack-sync` (built-in, `version-sync` mode)**: watches `pstack-update` issues containing `<!-- dsh-task {"current":"...","latest":"...","commit":"..."} -->` metadata, checks out the target commit in `upstream/cursor-plugins`, automatically installs workspace dependencies offline-first when `pnpm-lock.yaml` is present without `node_modules`, includes an upstream commit log summary in the Draft PR body, and executes the port procedure.
- **`investigate` (built-in, read-only mode)**: analyzes bug reports, questions, or performance regressions in an isolated worktree without creating commits, pushing branches, or opening PRs. The agent writes its findings to `.dsh-report.md`, and the worker posts the formatted analysis back to the GitHub issue.
- **`dsh-upgrade` (built-in)**: the shape a DSH release bump needs — implement, a self-healing `pnpm run vps:check` gate, the three narrow reviewers, and an `approval` node before the draft PR. Route it from a `dsh-upgrade` label; include the `dsh-task` metadata block in the issue so the risk tier comes from the version delta rather than a guess. The baseline follows the DSH rc channel only; an alpha pin is rejected.
- **`dsh-upgrade-auto` (built-in)**: the same DSH upgrade with the approval node removed. The target repository's risk policy decides the final gate: on `dsh-pstack` the DSH pin, `engines.dsh`, and API snapshot are exempted for patch/minor, while a major delta, protected files, or unknown metadata needs `gate-approved`. The rc-only instruction and the three reviewers are identical.
- **`dsh-bugfix` (built-in)**: reproduce the bug, add a regression test, keep the release surface closed (`package.json`, `pnpm-workspace.yaml`, `.github/workflows/`, the audit lock are forbidden), run `vps:check`, and open a draft PR that closes the issue. An `automerge` label on the issue is copied to the PR.
- **`release-sync` (built-in)**: an unattended upstream release. It starts a `major` task **without** an approval node because the profile sets `allow_major`, which the loader accepts only with a verification gate. It implements the release on one branch, runs a three-round `vps:check` loop, sends the diff to the three narrow reviewers, and opens a draft PR. Merge, `npm publish`, and the GitHub release stay human. Its instructions follow `docs/fork/RELEASE.md` in the target repository.

See [configs/issue-autosync.example.jsonc](configs/issue-autosync.example.jsonc) for a full multi-repo server configuration.

### Define the workflow yourself

The three built-in modes are only the default. A profile may declare its own `nodes` list, and the worker runs exactly that list — it does not inject a review pass, a self-heal round, or a task log you did not ask for:

```jsonc
{
  "profiles": {
    "my-flow": {
      "outcome": "draft_pr",
      "nodes": [
        { "id": "draft", "type": "agent", "preset": "initial" },
        { "id": "fix", "type": "loop", "max": 3, "until": "gate_passed",
          "on_exhausted": { "then": "pause", "question": "门禁三轮没过，要人工看看吗？" },
          "nodes": [
            { "id": "repair", "type": "agent", "preset": "verify_fix", "when": "gate_failed", "session": "previous" },
            { "id": "gate", "type": "run", "run": ["pnpm test"], "evidence": true, "on_failure": "continue" }
          ] },
        { "id": "confirm", "type": "approval", "question": "确认可以开 PR 吗？" }
      ]
    }
  }
}
```

Four node types, and nothing else:

| `type` | What the engine guarantees | Required | Optional |
| --- | --- | --- | --- |
| `agent` | Own session (unless `session` says otherwise), decision-file handling, exit code, a tree digest before and after, and whether the session actually resumed | — | `prompt`, `preset` (`initial`/`review`/`verify_fix`/`task_log`/`apply_review`), `focus` (`review` only), `session` (`new`/`resume`/`previous`/earlier node id) |
| `run` | Runs `run` in order, records every exit code and output tail, aborts on the first non-zero | `run` | `evidence` (non-zero counts as a gate failure), `on_failure` (`stop`/`continue`) |
| `approval` | Posts `question`, moves the issue to `needs-human`, and stops before landing | `question` | — |
| `loop` | Bounded by `max`, evaluates `until` after each pass, and applies a required `on_exhausted` disposition | `max`, `until`, `on_exhausted`, `nodes` | — |

Guards on any node: `when: always` (default) / `tree_changed` / `gate_failed` / `last_failed` / `attempt_gt_1`. When a loop runs out: `on_exhausted.then` must be `proceed`, `pause`, `retry`, or `fail`, and `pause`/`retry` also require a `question`. `retry` only ever follows a maintainer reply — the engine never resets a budget by itself. `on_exhausted.run` may roll the work tree back, but a command starting with `git push` or `gh pr` is rejected: undoing remote state is not "cleanup".

`outcome` decides how a finished workflow lands: `draft_pr` (commit, push, draft PR), `report` (post `.dsh-report.md`, no commit), or `none` (leave the work tree alone). It defaults to `draft_pr`.

The engine still enforces the parts that must not be configurable: a `draft_pr` workflow needs at least one `evidence: true` run, an `approval` must sit before landing, landing re-checks the tree digest and reruns the gate if the tree moved after the last green run, and an empty diff is never turned into a PR. A profile that declares both `nodes` and `instructions` is rejected at load time rather than guessing which one wins.

An `approval` node has no timeout yet: leaving `on_timeout` unset is required, and setting it is rejected at load time rather than silently ignored. A workflow that pauses (`approval`, or `on_exhausted.then: pause`) records where it stopped in the issue body as `pending`, so a maintainer reply can be matched to the node that asked. A resumed run replays the list from the top: agent nodes reuse their recorded session and continue the same conversation, while gate nodes run again because landing needs a digest from this run.

### Upgrade note: a profile without a gate now fails instead of finishing unverified

Until `0.5.1`, a non-investigate profile with an empty `verify_commands` ran the agent, opened a draft PR, and moved the issue to `done` with no verification at all — the PR body only said "gate passed (0 checks)". From `0.5.1` the worker refuses that task before the agent starts:

```
该任务配置没有 verify_commands，无法在没有任何验证的情况下标记完成。
profile "general" has no verify_commands; configure one in .github/issue-autosync.jsonc or AUTOSYNC_VERIFY_COMMANDS
```

The issue gets the failed label, the comment above, and no branch or PR. This is a deliberate behaviour change, not a bug: a green check with nothing behind it is worse than a loud failure. If an existing deployment stops processing `general` issues after upgrading, give it a gate in one of three ways:

| Where | What to set |
| --- | --- |
| The target repository | `.github/issue-autosync.jsonc` with `{"verify_commands":["pnpm test"]}` |
| The host | `AUTOSYNC_VERIFY_COMMANDS="go vet ./...;go test ./..."` (`;` or newline separated) |
| The profile | `verify_commands` on that profile in the server config |

Read-only analysis does not need a gate: the `investigate` profile is exempt because it posts a report instead of a change. If a task genuinely cannot be verified, move it to `investigate` rather than deleting the gate.

### Narrow review nodes report, they do not edit

One reviewer that both judges the diff and fixes it shares its own blind spots, so the built-in pipeline now runs three reviewers with one focus each — `runtime` (dependency and runtime drift), `port` (generated tree and port layer), and `evidence` (the recorded gates actually prove the change) — followed by one `apply-review` node that applies what they reported. A profile may use the same shape:

```jsonc
"nodes": [
  { "id": "implement", "type": "agent", "preset": "initial" },
  { "id": "gate", "type": "run", "run": ["pnpm test"], "evidence": true },
  { "id": "review-runtime", "type": "agent", "preset": "review", "focus": "runtime" },
  { "id": "review-port", "type": "agent", "preset": "review", "focus": "port" },
  { "id": "review-evidence", "type": "agent", "preset": "review", "focus": "evidence" },
  { "id": "apply-review", "type": "agent", "preset": "apply_review", "session": "resume" }
]
```

`focus` is only valid on `preset: review` and cannot be combined with a custom `prompt`; an unknown focus name is rejected at load time, not silently ignored.

The engine enforces the split, not the prompt: a focus node's tree digest must be identical before and after it runs. A reviewer that edits, creates, or deletes a file fails the task with `narrow review node "<id>" changed the working tree; reviewers report findings instead of editing`, and no pull request is opened. Each reviewer answers in one block at the end of its reply:

```
<findings>
- severity: high|medium|low
  file: path:line
  claim: what is wrong
  proof: the command or read that shows it
</findings>
```

`<findings>none</findings>` is the clean answer. A reply the worker cannot read, or one with no block at all, fails the task with `narrow review node "<id>" printed no readable findings` — a review that cannot be read did not happen, and treating it as approval is how a silent pass gets through. Bold or backticked keys and `-`/`*` bullets are accepted, and an entry without a `claim` is dropped. Findings are written to `<log_dir>/findings/<issue>-<node>.md` (`0600`, outside the repository), passed verbatim to `apply-review`, and listed by severity in the draft PR body, so the maintainer can re-run the `proof` instead of trusting the reviewer.

### Risk tiers

Every task carries a tier: `patch`, `minor`, or `major`. An explicit `risk:patch` / `risk:minor` / `risk:major` label wins (the highest one wins when several are present); otherwise the tier comes from the `dsh-task` metadata's `current` → `latest` delta; a task with neither is a `patch`. A prerelease step such as `0.2.2-rc.5` → `0.2.2-rc.6` is a patch, a different minor component is a minor, and a different major component is a major.

The tier decides whether a human stands between the work and the branch. A `major` task is refused **before the agent starts** unless its workflow declares an `approval` node or its profile sets `allow_major: true`:

```
risk: major needs a workflow with an approval node; profile "general" has none
```

The refusal is deliberate rather than a pause: a profile that cannot stop for a human is a configuration mistake, and a task paused for an approval the workflow never declared has nowhere to resume. Route those issues at a profile that has one — `dsh-upgrade` is the built-in example — or add the node yourself:

An unattended `major` run needs `allow_major: true` plus a real verification gate. The loader rejects `allow_major` when the profile has neither `verify_commands` nor an `evidence: true` run, so "no human" can never also mean "no checks". The approval then is the draft pull request itself: `major` is never eligible for automerge, so a person still decides before anything lands. `release-sync` uses this shape.

```jsonc
{ "id": "confirm", "type": "approval", "question": "确认可以开 PR 吗？" }
```

Every draft PR states its tier as `- Risk: <patch|minor|major>`, so a reviewer can see at a glance whether the change is expected to be routine.

### Gate modes

The engine gates added for breaking-change safety — the major-risk refusal and the report-only reviewer digest — run in one of three modes, set with `AUTOSYNC_GATES`:

| mode | behaviour |
| --- | --- |
| `enforce` (default) | Block. A `major` task without an approval node is refused before the agent starts; a reviewer that edits the tree fails the task. |
| `observe` | Record. The gate posts a comment naming what it would have blocked — and the line it would have used — then lets the task continue. |
| `off` | Skip. The gate neither blocks nor records. |

`observe` exists because a gate that blocks on its first day teaches people to add its exemption first and read it never. Run a new gate in `observe` for a week, read what it would have stopped, then switch to `enforce`. An unknown value is a configuration error at load time rather than a silent downgrade, so a typo cannot quietly disable a gate.

### Automerge pipeline

A repository may opt into a second pipeline that reviews and merges **worker-created** pull requests. It is off by default. Enable it per repository with an `automerge` block; `observe` runs the full review and comments what it would merge, while `enforce` also merges.

Every decision is keyed to the pull request's `headRefOid`. A review or gate result for an older commit is discarded when a new commit arrives. The merge itself is `gh pr merge --<method> --match-head-commit <sha>`; if anyone pushes between the review and the merge, GitHub rejects the merge instead of landing an unreviewed tree. The worker never passes `--admin` and never force-pushes.

The deterministic gates run before any agent spend. A pull request must be open, same-repository, based on the configured branch, authored by the worker, carrying the opt-in label, at or below `max_risk` (default `patch`; `major` is never allowed), in an allowed channel (`stable` or `rc` by default; `alpha` is never eligible), free of a maintainer `CHANGES_REQUESTED` review, `MERGEABLE` and `CLEAN` (a draft skips `CLEAN` until it is marked ready), at least one check run on the head commit with every run completed green, a complete file list, and inside the file, line, and `forbidden_paths` limits. A channel change, such as `rc -> stable` or `alpha -> rc`, requires a human even when the version delta is a patch. A linked issue that is still `auto-sync-running` pauses the PR; an unhandled maintainer review comment wins over the merge pipeline.

When the gates pass, the worker checks out the head commit in a fresh worktree, re-runs the profile's `verify_commands` (unless `recheck` is false), and asks one agent to audit the committed diff against `origin/<base>...HEAD`. The reviewer uses the same `<findings>` contract as the issue pipeline: a high or medium finding blocks, a low finding is posted but does not block, unreadable findings block, and a reviewer that edits the tree blocks. The agent never receives the GitHub token; only the Go worker merges. Set `review_agent` to a different backend when the implementer and reviewer should not be the same model.

```jsonc
"automerge": {
  "mode": "observe",        // off (default) | observe | enforce
  "max_risk": "patch",      // patch | minor; major is rejected at load time
  "require_label": "automerge",
  "merge_method": "squash", // squash | merge | rebase
  "max_files": 40,
  "max_lines": 1500,
  "forbidden_paths": [".github/workflows/", "CODEOWNERS"],
  "allowed_channels": ["stable", "rc"],
  "allow_channel_change": false,
  "recheck": true,
  "review": true,
  "review_agent": "",       // empty uses the profile's agent
  "max_per_run": 3
}
```

The opt-in label is a per-PR human decision: create the label in GitHub, then add it to a pull request. The worker copies the issue's `automerge` label to the PR it opens, so a maintainer can opt in once on the issue. Removing the label from either place stops the pipeline even if a review already passed. The durable state is written back to the PR as `auto-merge-blocked` or `auto-merged`, with a `<!-- dsh-merge sha=<sha> verdict=<...> -->` marker so the same head commit is not reviewed twice.

**Branch protection caveat.** The worker's token is the pull request author, and GitHub does not let an author approve its own PR. A base branch that requires an approving review will therefore block every automatic merge, even with `--admin` forbidden. `doctor` reads the protection settings and fails `enforce` when it sees a required approval count; if the token cannot read protection, it warns instead of pretending the setting is safe.

In `serve` mode, add the **Pull requests** and **Check suites** webhook events. The periodic sweep also lists open PRs carrying the opt-in label, so timer-only deployments work without new webhooks.

### In-repo overrides

When `allow_in_repo_config` is `true` (the default), a target repository may include `.github/issue-autosync.jsonc` (or `.issue-autosync.jsonc`) to customize project-specific `read_files`, `setup_commands`, `verify_commands`, `instructions`, `review_instructions`, and additive `forbidden_paths`. Security-sensitive settings (agent selection, credentials, timeouts, author permissions) remain strictly server-controlled. See [configs/in-repo.example.jsonc](configs/in-repo.example.jsonc).

### Risk policy checks

A repository can declare `.github/risk-policy.json` to let the worker publish a `Gate surface` and a `DSH review` check for every open pull request. The worker reads the policy from the **base branch**, so a pull request cannot change the rules that judge it. The policy is project data; the engine (`internal/risk`) and the check publication are generic.

```json
{
  "checks": { "gate": "Gate surface", "risk": "DSH review" },
  "approval_label": "gate-approved",
  "default": {
    "paths": { "protected": ["scripts/**", ".github/**", "package.json"], "allowed": ["**"] }
  },
  "policies": {
    "dsh-upgrade-auto": {
      "profile": "dsh-upgrade-auto",
      "branch_prefix": "auto/dsh-",
      "paths": {
        "docs": ["docs/**"],
        "meta": ["package.json", "pnpm-workspace.yaml"],
        "tests": ["tests/**"],
        "allowed": ["src/**", "docs/**", "package.json", "pnpm-workspace.yaml"],
        "protected": ["scripts/**", ".github/**", "package.json", "pnpm-workspace.yaml"],
        "forbidden": ["pstack/**"]
      },
      "thresholds": { "green": { "hand_loc": 300 }, "deep": { "hand_loc": 1000 } },
      "signals": [
        { "name": "pins", "command": "node scripts/check-dsh-pins.mjs", "failure": "fatal" },
        { "name": "invariants", "command": "node scripts/dsh-invariants.mjs --base {base} --head {head}", "output": "json", "failure": "fatal" }
      ],
      "exempt": { "profiles": ["dsh-upgrade-auto"], "risk": ["patch", "minor"], "paths": ["package.json", "pnpm-workspace.yaml"] }
    }
  }
}
```

`paths` drive diff classification; `thresholds` drive green/yellow/red; `signals` are project-specific commands (`fatal`, `red`, `deep`, or `ignore`); `exempt` lets a configured profile/risk bypass only the listed protected paths. The worker records a hash of head, labels, and policy in the check summary and refreshes the check when any of them changes. It dispatches the result through the target repository's `issue-autosync-check.yml`; the worker token needs `contents:write`, while that workflow uses the Actions `GITHUB_TOKEN` with `checks:write`. The workflow is transport only: the risk decision stays in the engine.

The file is read from `origin/<base_branch>`, never from the worktree. A task that could add `.github/issue-autosync.jsonc` to its own pull request would otherwise be able to set `verify_commands: ["true"]` and land with a gate that only ever passes, so a copy that exists only on the task branch is ignored and logged:

```text
ignoring .github/issue-autosync.jsonc: in-repo config is read from fork/main, never from the worktree
```

Land the governance change in its own pull request first; the next task picks it up. A syntax or safety error in that file still fails the task loudly rather than falling back to defaults.

## Isolation, Verification & Resilience

- **Per-issue `git worktree` isolation & controlled concurrency (`max_concurrency`)**: each claimed issue runs in `<workspace_root>/worktrees/<owner>/<repo>/issue-<number>`. When `max_concurrency > 1`, per-base-repo mutexes serialize shared clone/fetch operations while multiple issue or PR worktrees execute concurrently.
- **Linux `bubblewrap` filesystem sandbox (`sandbox`)**: supports `off`, `auto`, and strict `bwrap` modes on Linux hosts. Mounts `/` read-only, masks host `~/.ssh`, `~/.config/gh`, secret configs/env files, `log_dir`, and sibling worktrees with `tmpfs` / `/dev/null`, and exposes only the active worktree read-write to coding agents and shell hooks (`setup_commands`, `verify_commands`).
- **Draft PR review feedback loop**: watches `pull_request_review`, `pull_request_review_comment`, and open PR `issue_comment` events (plus sweep reconciliation) from repo maintainers, checks out the PR branch, applies fixes, re-runs review/verify gates, pushes updates, and marks handled with `<!-- dsh-pr-handled -->` (rejecting forks and skipping worker comments to prevent loops).
- **Automerge review-and-merge**: per-repo, off by default. Deterministic gates run first, then one agent reviews the committed diff in a fresh worktree at the head commit. The verdict is recorded per SHA, and `gh pr merge --match-head-commit` rejects a merge if the branch moved after the review. `doctor` checks the opt-in label, merge method, and branch-protection approval count before `enforce` is trusted.
- **Live progress comment**: creates a single `<!-- dsh-progress -->` comment on each processed issue and edits it in-place (`PATCH`) across preparation, implementation, review, verification, and completion stages (`progress_comment`, enabled by default).
- **Host lock (`flock` / `LockFileEx`)**: prevents overlapping cron/timer or manual invocations from racing on the host.
- **No silent ungated runs**: a profile outside investigation mode that has no `verify_commands` fails the issue before the agent starts, so a task can never reach `done` without a gate. Configure it through `.github/issue-autosync.jsonc` or `AUTOSYNC_VERIFY_COMMANDS`.
- **Post-review verification gate + self-healing**: verification now runs **before** the review pass, and the recorded exit code and output of every `verify_commands` entry are handed to the reviewer as evidence to audit. If the gate fails, the worker feeds the failure output back to the agent for up to `verify_max_retries` (default `1`) repair rounds before failing. When the review edits files, the gate is re-run so the evidence never describes a tree that no longer exists.
- **Remote check polling with one repair round**: the draft PR is opened as soon as the branch is pushed, because `pull_request` is what starts most CI workflows; polling a branch that no workflow listens to only waits for nothing. The worker then polls GitHub Actions check runs (`ci_wait_timeout`, default `20m`; `ci_poll_interval`, default `20s`) because the VPS host cannot run the full lint gate. If no check run appears within `ci_no_checks_grace` (default `2m`, for example a repo whose CI only runs on `main`), the worker records `no check runs appeared; nothing to verify remotely` and finishes instead of blocking. A failed run feeds `gh run view --log-failed` back to the agent for exactly one repair round; if checks still fail, the draft PR stays open but the issue moves to `needs-human` instead of `done`. Disable per profile with `poll_ci: false`.
- **Verification evidence in the draft PR body**: the PR quotes each recorded command, its exit code, and its output instead of a bare "gate passed" line, so a reviewer can see what actually ran.
- **Pre-commit guardrails**: strips control files (`.dsh-decision.json`, `.dsh-task-log.md`, `.dsh-report.md`), rejects edits under `forbidden_paths` (defaults to `.github/workflows/`), and blocks oversized files (`max_file_size_bytes`, default 5 MiB).
- **Graceful shutdown & orphan recovery**: on `SIGTERM`, failure reporting uses `context.WithoutCancel` with a bounded timeout so issues do not get stuck in `auto-sync-running`; stale running issues exceeding `stale_running_timeout` are automatically recovered on the next sweep.
- **Transient network backoff**: `gh` API calls and remote `git` operations (`clone`, `fetch`, `submodule update`, `push`) automatically retry temporary 5xx, rate-limit, and connection reset failures with exponential backoff.
- **Outbound status notifications**: optional webhook alerts to **Feishu/Lark**, **Slack**, **Discord**, **Telegram**, or **Generic HMAC JSON** endpoints on `needs_human`, `failed`, `stale_recovered`, and `done` transitions.
- **`serve` Webhook daemon + fallback sweep**: long-running mode listening for HMAC-SHA256 verified GitHub `issues`, `issue_comment`, `pull_request_review`, `pull_request_review_comment`, `pull_request`, and `check_suite` webhooks (plus `/healthz` health & concurrency stats) with deduplicated `inFlight`/`requeue` tracking.
- **Live streaming & log retention**: subprocess output streams live to `0600` per-issue logs in `log_dir` with automatic retention cleanup (`log_retention_days`, default `30`).

## State machine

GitHub labels are the durable state. The local process is stateless (with temporary per-issue worktrees cleaned up on completion or failure).

| Label | Meaning |
| --- | --- |
| Route label (e.g. `pstack-update`, `agent-task`) | New issue waiting for a worker |
| `auto-sync-running` | Worker claimed the issue and is running the agent |
| `auto-sync-done` | Draft pull request created, or no changes were needed |
| `auto-sync-failed` | Agent, verification gate, or Git failed; the issue has the error tail |
| `needs-human` | The agent wrote a decision request and is waiting for a maintainer reply |
| `automerge` (PR) | Human opt-in: this pull request may enter the review-and-merge pipeline |
| `auto-merge-blocked` (PR) | A deterministic gate or the merge reviewer stopped the merge; the PR comment names the reason |
| `auto-merged` (PR) | The reviewed head commit was merged automatically |

Issue body contract for `version-sync` profiles (`pstack-sync`):

```text
<!-- dsh-task {"current":"0.15.36","latest":"0.15.42","commit":"bf0c7cd..."} -->
```

For `general` profiles, the worker automatically maintains hidden state (`profile`, `branch`, `startedAt`, `session`) inside `<!-- dsh-task ... -->` as the issue progresses; issue authors do not need to write any metadata manually.

The label moves above are also a TLA+ model in [`model/`](model/README.md). TLC checks the label
machine for double claims, a done without a passing gate, and a pause that hides itself. Run
`make model` after changing a label move; `make model-teeth` proves the model can still fail. The Go
tests in `internal/model` run both and skip when Java or `tla2tools.jar` is absent.

### The lease decides ownership, not the label

Labels have no compare-and-swap, so two workers can read `pending`, both pass their check, and both
write `auto-sync-running`. The worker therefore claims an issue by creating a git ref before it
touches the label:

```text
refs/heads/auto/lease/issue-<n>   # one commit, message: lease owner=… nonce=… deadline=…
```

Creating a ref is atomic on the server: the first non-forced push wins and the second is rejected,
so the loser skips the issue before its agent starts. This holds across hosts and across processes
on one host, because it is the remote that decides, not a local lock.

| Situation | What happens |
| --- | --- |
| Ref absent | Non-forced push creates it; the pusher owns the issue |
| Ref present, deadline in the future | `AcquireLease` returns `held=false` and the worker skips the issue |
| Ref present, deadline passed | Takeover: `--force-with-lease` against the sha just read, so only one taker wins |
| Task finishes, fails, or pauses | The ref is deleted; a failed delete expires on its own |
| Lease taken over mid-run | The landing push is rejected and the stale worker cannot write the branch |

The fence is `PushBranchFenced` (`internal/workspace/lease.go`): the branch and a lease commit that
descends from the held sha go out in one `git push --atomic`. If the lease moved, the lease update is
not a fast-forward and the remote rejects the whole push, branch included.

Longest task = 2h agent + review + task log + 20m CI wait, so the default deadline is 3h. Raise it
with `AUTOSYNC_LEASE_TTL` (or `lease_ttl` in JSON) if your profile runs longer than that.

## Decision protocol

When the agent cannot settle a product decision, it writes `.dsh-decision.json` in the worktree root:

```json
{
  "questions": [
    {
      "id": "naming",
      "question": "Which branch naming convention should we use?",
      "options": [
        { "label": "A", "description": "auto/pstack-0.15.42" },
        { "label": "B", "description": "sync/pstack-0.15.42" }
      ],
      "recommended": "A"
    }
  ]
}
```

The worker posts the questions to the issue and adds `needs-human`, keeping the worktree on disk. It resumes only when an `OWNER`, `MEMBER`, or `COLLABORATOR` replies after the decision comment.

## Task logs

A separate agent task-log pass runs after implementation, review, and verification complete, writing `.dsh-task-log.md` only when there is something worth recording for maintainers. Each actionable item goes under `## Findings` with `Category`, `Command`, `Exit`, `Workaround`, and `Owner` fields. The worker moves non-empty logs to `log_dir/task-logs/` with mode `0600` and removes the workspace copy so they are never committed or uploaded to GitHub.

Aggregate recurring signals across recent task logs:

```bash
issue-autosync task-log-report --limit 20
issue-autosync task-log-report --log-dir /var/log/issue-autosync --limit 50
```

The same aggregate is injected into every review prompt. When one signature has repeated (`x2` or
more), the review is told to turn it into a gate or escalate with the decision file; passing
silently is not an option, because a repeat means the environment is the defect.

## CLI usage

```bash
# Oneshot sweep across all configured repositories and routes (used by systemd.timer)
issue-autosync --config /etc/issue-autosync.jsonc

# Run as a continuous Webhook + reconciliation sweep daemon
issue-autosync serve --config /etc/issue-autosync.jsonc

# Preview pending tasks and rendered prompts without mutating labels or branches
issue-autosync --config /etc/issue-autosync.jsonc --dry-run

# Run preflight environment & connectivity diagnostics (optionally test notifications)
issue-autosync doctor --config /etc/issue-autosync.jsonc
issue-autosync doctor --config /etc/issue-autosync.jsonc --notify-test

# Aggregate recurring findings from recent task logs
issue-autosync task-log-report --config /etc/issue-autosync.jsonc --limit 20

# Process a single issue directly (useful for testing or manual runs)
issue-autosync --config /etc/issue-autosync.jsonc --repo owner/repo --issue 42
```

When `--config` and `AUTOSYNC_CONFIG` are unset, `issue-autosync` falls back to legacy single-repo `AUTOSYNC_*` environment variables for 100% backward compatibility.

## Webhook daemon (`serve`) & Notifications

To react to new labels, maintainer decision replies, and Draft PR review comments within seconds instead of waiting for the fallback sweep:

1. Configure `server` in `/etc/issue-autosync.jsonc` and set `AUTOSYNC_WEBHOOK_SECRET` in `/etc/issue-autosync.env` (or `webhook_secret_file`). Unsigned requests are rejected (`503` if unconfigured, `401` on signature mismatch).
2. Reverse-proxy HTTPS traffic (e.g. Caddy or Nginx) to `127.0.0.1:8080/webhook/github`. `GET /healthz` exposes `queue_depth`, `active_workers`, `max_concurrency`, and running state.
3. In GitHub repository or organization settings, add a Webhook:
   - **Payload URL**: `https://your-host.example.com/webhook/github`
   - **Content type**: `application/json`
   - **Secret**: same value as `AUTOSYNC_WEBHOOK_SECRET`
   - **Events**: `Issues`, `Issue comments`, `Pull request reviews`, `Pull request review comments`, `Pull requests`, and `Check suites`
4. Configure `notify` in `/etc/issue-autosync.jsonc` (or `AUTOSYNC_NOTIFY_URL`) to receive alerts on Feishu/Lark, Slack, Discord, Telegram, or a custom HMAC-signed webhook when an issue pauses for `needs-human`, fails, or is recovered.

To switch a VPS from timer polling to daemon mode:

```bash
sudo systemctl disable --now issue-autosync.timer
sudo cp systemd/issue-autosync-serve.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now issue-autosync-serve.service
```

## Panel

`issue-autosync serve` can also host a read-only web panel for runs, steps, token usage, and workflows. It is off unless `panel.enabled` is true and all three credentials are set.

```bash
# 1. Generate the password hash (type the password, press Enter, keep the printed line)
issue-autosync panel-passwd

# 2. Put the credentials in the 0600 env file the systemd unit already reads
sudo tee -a /etc/issue-autosync.env >/dev/null <<'EOF'
AUTOSYNC_PANEL_USER=ops
AUTOSYNC_PANEL_PASSWORD_HASH=pbkdf2-sha256$600000$...$...
AUTOSYNC_PANEL_SECRET=<32+ random bytes, e.g. openssl rand -hex 32>
EOF

# 3. Enable it in the JSONC config
# "panel": { "enabled": true, "session_ttl": "12h", "run_retention_days": 30 }
```

The panel listens on the same address as `serve` (`/panel`). It is read-only: no route mutates labels, branches, or worktrees.

| Route | Shows |
| --- | --- |
| `/panel/` | queue depth, active workers, uptime, today's token total, a 14-day token chart, the status split, live runs, recent runs, recent failures (figures and live rows poll every 3s) |
| `/panel/runs` | run history with repo/status filters |
| `/panel/runs/<id>` | step timeline (path, type, attempt, duration, exit code, token usage, output tail), run log tail, latest task log, findings |
| `/panel/workflows` | every configured repo route and the workflow it will run |
| `/panel/workflows/<owner>/<repo>/<profile>` | the workflow's node graph (kinds, guards, loop bounds, session reuse, approval points), average step duration per node, plus its recent runs |
| `/panel/api/overview`, `/panel/api/runs`, `/panel/api/runs/<id>`, `/panel/api/workflows`, `/panel/api/log?run=<id>` | the same data as JSON |

Run history is written to `log_dir/runs/YYYY-MM-DD.jsonl`, one event per line (`run_started`, `step_started`, `step_finished`, `usage`, `run_finished`), mode `0600`, pruned by `panel.run_retention_days`. A run without a `run_finished` event shows as `interrupted`. Charts are server-rendered SVG, so the panel needs no browser library and works offline.

Token usage appears only when the agent CLI reports it. `pi` runs with `--mode json`, and the adapter sums the `usage` of each completed assistant message. `dsh` 0.2.2 emits usage on its `status` / `step_end` events (`{"inputTokens":342,"outputTokens":129,"totalTokens":102615,"cacheReadTokens":102144}`), where `totalTokens` is the cumulative total; the adapter reads the last one and shows `—` when no usage event appears. `dsh` reports no cost, so the panel leaves cost empty.

**Exposure.** The default listen address is `127.0.0.1:8080`, so reach the panel through an SSH tunnel or Tailscale, not by opening the port. Login is rate-limited to 5 failures per 5 minutes per address, and the session cookie is HMAC-signed with `AUTOSYNC_PANEL_SECRET` (12h fixed lifetime, `HttpOnly`, `SameSite=Lax`). Logs are shown **unredacted**: they contain prompts, commands, and diffs. Rotate the secret to invalidate all sessions; changing the password hash requires a restart.

## Requirements

- Go 1.25 or newer to build.
- `git`, `gh`, and either `dsh` or `pi` on the worker host (plus project build tools such as `pnpm` when target repositories use them).
- A DSH profile configured when `agent=dsh`.
- A GitHub token with `Contents`, `Issues`, and `Pull requests` write access (plus `Actions` if workflows touch it).
- A git deploy key or SSH key with push access to target repositories.

## Build, Test & CI/Release

```bash
go test ./...
go vet ./...
go build -o bin/issue-autosync ./cmd/issue-autosync
```

GitHub Actions workflows are included:
- [.github/workflows/ci.yml](.github/workflows/ci.yml): runs `gofmt` check, `go vet`, `go test -race` (with `bubblewrap` installed on Ubuntu), Windows unit tests, and Linux `amd64` cross-compilation verification.
- [.github/workflows/release.yml](.github/workflows/release.yml): triggers on `v*` tags to build `linux-amd64`, `linux-arm64`, and `windows-amd64.exe` binaries with `SHA256SUMS.txt` and publish a GitHub Release.

Linux build from Windows:

```powershell
$env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'; go build -trimpath -o bin/issue-autosync-linux-amd64 ./cmd/issue-autosync
```

## Configuration

When using a JSONC file (`AUTOSYNC_CONFIG=/etc/issue-autosync.jsonc`), see [configs/issue-autosync.example.jsonc](configs/issue-autosync.example.jsonc).

When using legacy environment-only configuration without a JSONC file, all settings come from `AUTOSYNC_*` variables:

| Variable | Default |
| --- | --- |
| `AUTOSYNC_CONFIG` | empty (falls back to env mode below) |
| `AUTOSYNC_REPO` | `paipaipai666/dsh-pstack` |
| `AUTOSYNC_BASE_BRANCH` | `fork/main` |
| `AUTOSYNC_WORKSPACE` | `/srv/issue-autosync/dsh-pstack` |
| `AUTOSYNC_WORKSPACE_ROOT` | empty |
| `AUTOSYNC_LOG_DIR` | `/var/log/issue-autosync` |
| `AUTOSYNC_GH_COMMAND` | `gh` |
| `AUTOSYNC_GIT_COMMAND` | `git` |
| `AUTOSYNC_AGENT` | `dsh` |
| `AUTOSYNC_DSH_COMMAND` | `dsh` |
| `AUTOSYNC_DSH_PROFILE` | `headless` |
| `AUTOSYNC_DSH_ARGS` | empty |
| `AUTOSYNC_DSH_TIMEOUT` | `2h` |
| `AUTOSYNC_REVIEW_TIMEOUT` | `30m` |
| `AUTOSYNC_LEASE_TTL` | `3h` (how long a claim survives without a release) |
| `AUTOSYNC_WORKER_ID` | `<hostname>-<pid>` (recorded in the lease message) |
| `AUTOSYNC_CI_WAIT_TIMEOUT` | `20m` |
| `AUTOSYNC_CI_POLL_INTERVAL` | `20s` |
| `AUTOSYNC_CI_NO_CHECKS_GRACE` | `2m` (no check run by then means the branch triggers nothing) |
| `AUTOSYNC_PI_COMMAND` | `pi` |
| `AUTOSYNC_PI_ARGS` | empty |
| `AUTOSYNC_BRANCH_PREFIX` | `auto/pstack-` |
| `AUTOSYNC_DECISION_FILE` | `.dsh-decision.json` |
| `AUTOSYNC_SETUP_COMMANDS` | empty (`;` or newline separated) |
| `AUTOSYNC_VERIFY_COMMANDS` | empty (`;` or newline separated) |
| `AUTOSYNC_LABEL_PENDING` | `pstack-update` |
| `AUTOSYNC_LABEL_RUNNING` | `auto-sync-running` |
| `AUTOSYNC_LABEL_DONE` | `auto-sync-done` |
| `AUTOSYNC_LABEL_FAILED` | `auto-sync-failed` |
| `AUTOSYNC_LABEL_NEEDS_HUMAN` | `needs-human` |
| `AUTOSYNC_LISTEN` | `127.0.0.1:8080` (`serve` mode bind address) |
| `AUTOSYNC_WEBHOOK_PATH` | `/webhook/github` |
| `AUTOSYNC_WEBHOOK_SECRET` | empty (required to accept webhooks in `serve` mode) |
| `AUTOSYNC_WEBHOOK_SECRET_FILE` | empty |
| `AUTOSYNC_POLL_INTERVAL` | `10m` (`0s` disables periodic sweeps in `serve` mode) |
| `AUTOSYNC_NOTIFY_URL` | empty |
| `AUTOSYNC_NOTIFY_TYPE` | auto-detected from URL (`feishu`, `slack`, `discord`, `telegram`, `generic`) |
| `AUTOSYNC_NOTIFY_SECRET` | empty |
| `AUTOSYNC_NOTIFY_CHAT_ID` | empty (required for `telegram`) |
| `AUTOSYNC_NOTIFY_EVENTS` | `needs_human,failed,stale_recovered` |
| `AUTOSYNC_MAX_CONCURRENCY` | `1` |
| `AUTOSYNC_PROGRESS_COMMENT` | `true` |
| `AUTOSYNC_SANDBOX` | `off` (`off`, `auto`, or `bwrap`) |
| `AUTOSYNC_BWRAP_COMMAND` | `bwrap` |
| `AUTOSYNC_DRY_RUN` | `0` |

Quote values that contain spaces, for example `AUTOSYNC_PI_ARGS='--provider magpie --model workbuddy/deepseek-v4.1-flash'`.

## VPS install

The worker is meant to run as a dedicated user, not root.

Build the Linux binary with `make linux`, which sets `GOOS=linux GOARCH=amd64 CGO_ENABLED=0`.
A plain `go build -o bin/issue-autosync-linux-amd64` on Windows or macOS produces a host binary
with a misleading name; installing it makes every run fail with `cannot execute binary file: Exec
format error`. Confirm the upload before swapping it in:

```bash
file /tmp/issue-autosync && sha256sum /tmp/issue-autosync
```

```bash
sudo useradd --system --create-home --shell /bin/bash issue-sync
sudo install -d -o issue-sync -g issue-sync /srv/issue-autosync /var/log/issue-autosync
sudo install -d -m 700 -o issue-sync -g issue-sync /home/issue-sync/.ssh
sudo install -m 600 -o issue-sync -g issue-sync /root/.ssh/dsh-sync_ed25519 /home/issue-sync/.ssh/dsh-sync_ed25519
sudo install -m 600 -o issue-sync -g issue-sync /root/.ssh/known_hosts /home/issue-sync/.ssh/known_hosts
sudo -u issue-sync git config --global user.name issue-autosync
sudo -u issue-sync git config --global user.email issue-autosync@users.noreply.github.com
```

Install and authenticate the selected agent and `gh` CLI for `issue-sync`:

```bash
sudo -u issue-sync -i dsh plugin --profile headless add @paipaipai666/dsh-pstack@latest
sudo -u issue-sync -i magpie dsh workbuddy/deepseek-v4.1-flash
sudo -u issue-sync -i gh auth login --hostname github.com --with-token < /etc/issue-autosync.token
```

For Pi, install it globally and authenticate a provider with `pi auth` or `--api-key` in `AUTOSYNC_PI_ARGS` / `pi_args`:

```bash
sudo npm install -g --ignore-scripts @earendil-works/pi-coding-agent
sudo -u issue-sync -i pi auth login
```

Create `/etc/issue-autosync.env` (and `/etc/issue-autosync.jsonc` for multi-repo setups) with mode `0600` owned by `issue-sync`:

```bash
sudo install -m 0600 -o issue-sync -g issue-sync /dev/null /etc/issue-autosync.env
sudo editor /etc/issue-autosync.env
sudo cp configs/issue-autosync.example.jsonc /etc/issue-autosync.jsonc
sudo chown issue-sync:issue-sync /etc/issue-autosync.jsonc
sudo chmod 0600 /etc/issue-autosync.jsonc
```

Set `AUTOSYNC_CONFIG=/etc/issue-autosync.jsonc` inside `/etc/issue-autosync.env`.

Install the binary and systemd units:

```bash
sudo install -m 0755 bin/issue-autosync-linux-amd64 /usr/local/bin/issue-autosync
sudo cp systemd/issue-autosync.service /etc/systemd/system/
sudo cp systemd/issue-autosync.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now issue-autosync.timer
```

Check one run before enabling the timer:

```bash
sudo -u issue-sync bash -lc 'set -a; . /etc/issue-autosync.env; set +a; /usr/local/bin/issue-autosync --dry-run'
```

## Guardrails

- The worker never runs `git push --force`.
- The worker merges a pull request only under an enabled `automerge` policy, only worker-created PRs at or below `max_risk`, only with the opt-in label, only after the reviewed head commit passes the deterministic gates and the agent review, and only with `--match-head-commit`. It never uses `--admin`.
- The worker never edits the configured `base_branch`.
- Agents execute with stripped GitHub/SSH credentials and no `.git` directory write access.
- A failing run adds `auto-sync-failed`, posts the error tail to the issue, and cleans up the temporary worktree.
- A decision request adds `needs-human`, stops without creating a PR, and preserves the worktree for resume.
- Full `vp run ci` remains a GitHub Actions responsibility for `dsh-pstack`. The VPS runs the lighter configured checks.