# Issue automation worker

`issue-autosync` is a small Go worker that turns a labeled GitHub issue into an automated agent task. The pstack sync is one task profile, not the boundary of the project.

The current pstack profile watches issues labelled `pstack-update`, runs the configured coding agent headlessly against the fork checkout, and opens a draft pull request. It never merges and never changes the base branch.

## Why Go

- Single static binary. The VPS does not need a runtime installed for the worker.
- The worker is a process orchestrator, not a compute service. Go keeps its memory overhead small.
- `os/exec` and `encoding/json` cover the whole integration with `gh`, `git`, and the selected agent.
- The repository can be tested on Windows and cross-compiled for Linux.

## Agents

`AUTOSYNC_AGENT` selects the executor. The default is `dsh`; `pi` uses the Pi coding agent through `pi --print --no-session`. Both adapters receive the task prompt as a command-line argument. DSH persists a session ID in the issue metadata so a maintainer reply can continue the same conversation; Pi runs stateless because Pi 1.5.2 session creation and resume hang in headless mode, so a Pi continuation gets the maintainer answer plus the existing workspace state in a fresh prompt.

For Pi, install the CLI and select it in `/etc/issue-autosync.env`:

```bash
npm install -g --ignore-scripts @earendil-works/pi-coding-agent
AUTOSYNC_AGENT=pi
AUTOSYNC_PI_ARGS=--provider magpie --model workbuddy/deepseek-v4.1-flash
```

Pi has no permission-mode or approval-policy flags; it runs with its default read, bash, edit, and write tools in the configured workspace. Use a dedicated worker account or container so the agent cannot reach unrelated host data.

## State machine

GitHub labels are the durable state. The local process is stateless.

| Label | Meaning |
| --- | --- |
| `pstack-update` | New update issue, waiting for a worker |
| `auto-sync-running` | Worker claimed the issue and is running the agent |
| `auto-sync-done` | Draft pull request created, or no changes were needed |
| `auto-sync-failed` | Agent or Git failed; the issue has the error tail |
| `needs-human` | The agent wrote a decision request and is waiting for a maintainer reply |

Issue body contract:

```text
<!-- dsh-task {"current":"0.15.36","latest":"0.15.42","commit":"bf0c7cd..."} -->
```

The worker refuses to start without this metadata.

## Decision protocol

When the agent cannot settle a product decision, it writes `.dsh-decision.json` in the repository root:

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

The worker posts the questions to the issue and adds `needs-human`. It resumes only when an owner, member, or collaborator replies after the decision comment. The reply is used in a dedicated continuation prompt.

When the agent emits a session event, the worker stores the session ID in the hidden issue metadata and resumes that same session after the reply. The `session` field is omitted for older issues; those fall back to a fresh agent run with the reply in the prompt.

## Task logs

A separate agent task-log pass is run after the implementation completes and asks the agent to write `.dsh-task-log.md` when the run produced something worth recording for maintainers. The log records the environment (ISO time, OS, the agent version, and the project version changed by the task when relevant) and any obstacles, better approaches found later, skill or plugin failures, and harness problems. If there is nothing worth recording, the agent skips the file.

The worker writes a non-empty log to `AUTOSYNC_LOG_DIR/task-logs/` as `<date>-issue-<number>.md` with mode `0600` and removes the workspace copy. Task logs stay on the worker host and are never committed to the repository or uploaded to GitHub.

## Review pass

After the implementation agent finishes, the worker runs a separate review agent over the uncommitted working tree. The reviewer compares the changes against `origin/<base>`, checks generated output, tests, and user-facing documentation for stale version references, then fixes concrete problems in place. The worker commits the review fixes together with the implementation. The review pass cannot commit, push, or change the task goal.

## Requirements

- Go 1.25 or newer to build.
- `git`, `gh`, `pnpm`, and either `dsh` or `pi` on the worker host.
- A DSH profile with the pstack bundle installed when `AUTOSYNC_AGENT=dsh`.
- A GitHub token with `Contents`, `Issues`, `Pull requests`, and `Actions` write access.
- A git deploy key, or an SSH key with push access to the fork.

## Build and test

```bash
go test ./...
go vet ./...
go build -o bin/issue-autosync ./cmd/issue-autosync
```

Linux build from Windows:

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/issue-autosync-linux-amd64 ./cmd/issue-autosync
```

## Configuration

All settings come from the environment. The defaults are suitable for the `issue-sync` user on the VPS.

| Variable | Default |
| --- | --- |
| `AUTOSYNC_REPO` | `paipaipai666/dsh-pstack` |
| `AUTOSYNC_BASE_BRANCH` | `fork/main` |
| `AUTOSYNC_WORKSPACE` | `/srv/issue-autosync/dsh-pstack` |
| `AUTOSYNC_LOG_DIR` | `/var/log/issue-autosync` |
| `AUTOSYNC_GH_COMMAND` | `gh` |
| `AUTOSYNC_GIT_COMMAND` | `git` |
| `AUTOSYNC_AGENT` | `dsh` |
| `AUTOSYNC_DSH_COMMAND` | `dsh` |
| `AUTOSYNC_DSH_PROFILE` | `headless` |
| `AUTOSYNC_DSH_ARGS` | empty |
| `AUTOSYNC_DSH_TIMEOUT` | `2h` |
| `AUTOSYNC_PI_COMMAND` | `pi` |
| `AUTOSYNC_PI_ARGS` | empty |
| `AUTOSYNC_BRANCH_PREFIX` | `auto/pstack-` |
| `AUTOSYNC_DECISION_FILE` | `.dsh-decision.json` |
| `AUTOSYNC_LABEL_PENDING` | `pstack-update` |
| `AUTOSYNC_LABEL_RUNNING` | `auto-sync-running` |
| `AUTOSYNC_LABEL_DONE` | `auto-sync-done` |
| `AUTOSYNC_LABEL_FAILED` | `auto-sync-failed` |
| `AUTOSYNC_LABEL_NEEDS_HUMAN` | `needs-human` |
| `AUTOSYNC_DRY_RUN` | `0` |

Quote values that contain spaces, for example `AUTOSYNC_PI_ARGS="--provider magpie --model workbuddy/deepseek-v4.1-flash"`.

## VPS install

The worker is meant to run as a dedicated user, not root.

```bash
sudo useradd --system --create-home --shell /bin/bash issue-sync
sudo install -d -o issue-sync -g issue-sync /srv/issue-autosync /var/log/issue-autosync
sudo install -d -m 700 -o issue-sync -g issue-sync /home/issue-sync/.ssh
sudo install -m 600 -o issue-sync -g issue-sync /root/.ssh/dsh-sync_ed25519 /home/issue-sync/.ssh/dsh-sync_ed25519
sudo install -m 600 -o issue-sync -g issue-sync /root/.ssh/known_hosts /home/issue-sync/.ssh/known_hosts
sudo -u issue-sync git config --global user.name issue-autosync
sudo -u issue-sync git config --global user.email issue-autosync@users.noreply.github.com
sudo -u issue-sync git clone git@github.com:paipaipai666/dsh-pstack.git /srv/issue-autosync/dsh-pstack
sudo -u issue-sync git -C /srv/issue-autosync/dsh-pstack submodule update --init --recursive
sudo -u issue-sync -H bash -lc 'cd /srv/issue-autosync/dsh-pstack && pnpm install --frozen-lockfile --ignore-scripts'
```

Install `pnpm` 12.15.0, the version in `devEngines`, before that install. The worker does not install dependencies on its own; the pstack port expects them in the workspace.

Install and authenticate the selected agent for the same user:

```bash
sudo -u issue-sync -i dsh plugin --profile headless add @paipaipai666/dsh-pstack@latest
sudo -u issue-sync -i magpie dsh workbuddy/deepseek-v4.1-flash
sudo -u issue-sync -i gh auth login --hostname github.com --with-token < /etc/issue-autosync.token
```

For Pi, install it globally and authenticate a provider with `pi auth` or `--api-key` in `AUTOSYNC_PI_ARGS`:

```bash
sudo npm install -g --ignore-scripts @earendil-works/pi-coding-agent
sudo -u issue-sync -i pi auth login
```

Create `/etc/issue-autosync.env` with the non-secret settings, set its mode to `0600`, and give it to the worker user so the manual dry-run below can read it. Put `GH_TOKEN` in the environment file only if the worker should use it instead of the user's `gh` login.

```bash
sudo install -m 0600 /dev/null /etc/issue-autosync.env
sudo editor /etc/issue-autosync.env
sudo chown issue-sync:issue-sync /etc/issue-autosync.env
```

Install the binary and units:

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
- The worker never merges a pull request.
- The worker never edits `fork/main`.
- A failing run adds `auto-sync-failed` and posts the error tail to the issue.
- A decision request adds `needs-human` and stops without creating a PR.
- Full `vp run ci` remains a GitHub Actions responsibility. The VPS runs the lighter local checks.
