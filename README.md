# Issue automation worker

`pstack-autosync` is a small Go worker that turns a labeled GitHub issue into an automated agent task. The pstack sync is one task profile, not the boundary of the project.

The current pstack profile watches issues labelled `pstack-update`, runs DSH headless against the fork checkout, and opens a draft pull request. It never merges and never changes the base branch.

## Why Go

- Single static binary. The VPS does not need a runtime installed for the worker.
- The worker is a process orchestrator, not a compute service. Go keeps its memory overhead small.
- `os/exec` and `encoding/json` cover the whole integration with `gh`, `git`, and `dsh`.
- The repository can be tested on Windows and cross-compiled for Linux.

## State machine

GitHub labels are the durable state. The local process is stateless.

| Label | Meaning |
| --- | --- |
| `pstack-update` | New update issue, waiting for a worker |
| `auto-sync-running` | Worker claimed the issue and is running DSH |
| `auto-sync-done` | Draft pull request created, or no changes were needed |
| `auto-sync-failed` | DSH or Git failed; the issue has the error tail |
| `needs-human` | DSH wrote a decision request and is waiting for a maintainer reply |

Issue body contract:

```text
<!-- dsh-pstack-sync {"current":"0.15.36","latest":"0.15.42","commit":"bf0c7cd..."} -->
```

The worker refuses to start without this metadata.

## Decision protocol

When DSH cannot settle a product decision, it writes `.dsh-decision.json` in the repository root:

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

The worker posts the questions to the issue and adds `needs-human`. It resumes only when an owner, member, or collaborator replies after the decision comment. The reply is passed back into the DSH prompt.

When DSH emits a session event, the worker stores the session ID in the hidden issue metadata and resumes that same session after the reply. The `session` field is omitted for older issues; those fall back to a fresh DSH run with the reply in the prompt.

## Task logs

DSH is asked to write `.dsh-task-log.md` when a run produced something worth recording for maintainers. The log records the environment (ISO time, OS, DSH version, and the project version changed by the task when relevant) and any obstacles, better approaches found later, skill or plugin failures, and harness problems. If there is nothing worth recording, DSH skips the file.

The worker moves a non-empty log into `docs/fork/task-logs/` as `<date>-issue-<number>.md` before committing. The log therefore lands with the task PR when it is merged.

## Requirements

- Go 1.25 or newer to build.
- `git`, `gh`, `pnpm`, and `dsh` on the worker host.
- A DSH profile with the pstack bundle installed.
- A GitHub token with `Contents`, `Issues`, `Pull requests`, and `Actions` write access.
- A git deploy key, or an SSH key with push access to the fork.

## Build and test

```bash
go test ./...
go vet ./...
go build -o bin/pstack-autosync ./cmd/pstack-autosync
```

Linux build from Windows:

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/pstack-autosync-linux-amd64 ./cmd/pstack-autosync
```

## Configuration

All settings come from the environment. The defaults are suitable for the `pstack-sync` user on the VPS.

| Variable | Default |
| --- | --- |
| `PSTACK_REPO` | `paipaipai666/dsh-pstack` |
| `PSTACK_BASE_BRANCH` | `fork/main` |
| `PSTACK_WORKSPACE` | `/srv/dsh-sync/dsh-pstack` |
| `PSTACK_LOG_DIR` | `/var/log/pstack-autosync` |
| `PSTACK_GH_COMMAND` | `gh` |
| `PSTACK_GIT_COMMAND` | `git` |
| `PSTACK_DSH_COMMAND` | `dsh` |
| `PSTACK_DSH_PROFILE` | `headless` |
| `PSTACK_DSH_ARGS` | empty |
| `PSTACK_DSH_TIMEOUT` | `2h` |
| `PSTACK_BRANCH_PREFIX` | `auto/pstack-` |
| `PSTACK_DECISION_FILE` | `.dsh-decision.json` |
| `PSTACK_LABEL_PENDING` | `pstack-update` |
| `PSTACK_LABEL_RUNNING` | `auto-sync-running` |
| `PSTACK_LABEL_DONE` | `auto-sync-done` |
| `PSTACK_LABEL_FAILED` | `auto-sync-failed` |
| `PSTACK_LABEL_NEEDS_HUMAN` | `needs-human` |
| `PSTACK_DRY_RUN` | `0` |

## VPS install

The worker is meant to run as a dedicated user, not root.

```bash
sudo useradd --system --create-home --shell /bin/bash pstack-sync
sudo install -d -o pstack-sync -g pstack-sync /srv/dsh-sync /var/log/pstack-autosync
sudo install -d -m 700 -o pstack-sync -g pstack-sync /home/pstack-sync/.ssh
sudo install -m 600 -o pstack-sync -g pstack-sync /root/.ssh/dsh-sync_ed25519 /home/pstack-sync/.ssh/dsh-sync_ed25519
sudo install -m 600 -o pstack-sync -g pstack-sync /root/.ssh/known_hosts /home/pstack-sync/.ssh/known_hosts
sudo -u pstack-sync git config --global user.name pstack-autosync
sudo -u pstack-sync git config --global user.email pstack-autosync@users.noreply.github.com
sudo -u pstack-sync git clone git@github.com:paipaipai666/dsh-pstack.git /srv/dsh-sync/dsh-pstack
sudo -u pstack-sync git -C /srv/dsh-sync/dsh-pstack submodule update --init --recursive
```

Install and authenticate DSH for the same user:

```bash
sudo -u pstack-sync -i dsh plugin --profile headless add @paipaipai666/dsh-pstack@latest
sudo -u pstack-sync -i magpie dsh workbuddy/deepseek-v4.1-flash
sudo -u pstack-sync -i gh auth login --hostname github.com --with-token < /etc/pstack-autosync.token
```

Create `/etc/pstack-autosync.env` with the non-secret settings and set its mode to `0600`. Put `GH_TOKEN` in the environment file only if the worker should use it instead of the user's `gh` login.

```bash
sudo install -m 0600 /dev/null /etc/pstack-autosync.env
sudo editor /etc/pstack-autosync.env
```

Install the binary and units:

```bash
sudo install -m 0755 bin/pstack-autosync-linux-amd64 /usr/local/bin/pstack-autosync
sudo cp systemd/pstack-autosync.service /etc/systemd/system/
sudo cp systemd/pstack-autosync.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now pstack-autosync.timer
```

Check one run before enabling the timer:

```bash
sudo -u pstack-sync bash -lc 'set -a; . /etc/pstack-autosync.env; set +a; /usr/local/bin/pstack-autosync --dry-run'
```

## Guardrails

- The worker never runs `git push --force`.
- The worker never merges a pull request.
- The worker never edits `fork/main`.
- A failing run adds `auto-sync-failed` and posts the error tail to the issue.
- A decision request adds `needs-human` and stops without creating a PR.
- Full `vp run ci` remains a GitHub Actions responsibility. The VPS runs the lighter local checks.
