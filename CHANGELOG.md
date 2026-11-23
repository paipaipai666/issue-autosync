# Changelog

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