# Formal model of the issue label machine

`IssueAutomation.tla` is a TLA+ model of one thing: how a worker moves an issue through its
labels. TLC, the TLA+ model checker, explores every interleaving of the model and reports a
counterexample trace when a property breaks.

This is a gate for the design, not for the code. The model is small on purpose. It keeps the label
writes and the read-then-write gap in `claimTarget`. It drops git, `gh`, and the agent.

## What the model mirrors

| Model action | Code | Label move |
| --- | --- | --- |
| `AtomicClaim` / `StaleClaim` | `claimTarget` in `internal/worker/worker.go:985` | pending → running |
| `Resume` | `Run` when a maintainer reply exists, `internal/worker/worker.go:359` | needsHuman → running |
| `RunGate` | `runVerifyGate` before review | no label move |
| `Finish` | `labels(add=Done, remove=Running)` | running → done |
| `Fail` | `failTarget` | running → failed |
| `AskDecision` | `labels(add=NeedsHuman, remove=Running\|Done)`, `internal/worker/worker.go:833` | running → needsHuman |
| `Crash` | host dies with the running label set | none, owner lost |
| `RecoverStale` | `recoverStaleRunning` | running → failed |

## Properties

`IssueAutomation.cfg` checks these on a bounded model of two issues and two workers:

| Property | Question it answers |
| --- | --- |
| `TypeOK` | every action keeps the state well-formed |
| `NoDoubleClaim` | can two workers own one issue? |
| `RunningHasOwner` | can a running label outlive its owner, except after a crash? |
| `GateBeforeDone` | can an issue be done without the gate passing? |
| `PausedIsAnnounced` | can an issue wait for a human without saying so? |
| `OwnerMatchesLabel` | can a finished issue still be owned? |
| `FailedIsNotPaused` | can a failed issue look resumable? |
| `DonePassedGate` | can any configuration finish an issue without a gate? |

The first run generated 1,075,838 states (178,929 distinct) in about 3 seconds and found no
violation:

```
Model checking completed. No error has been found.
1075838 states generated, 178929 distinct states found, 0 states left on queue.
```

## The model has teeth

A green check means nothing if the model cannot fail. `MultiHost.cfg` sets
`SingleWorkerHost = FALSE`, which is the real configuration when the same issue is watched from two
hosts. TLC finds the double claim in five states:

```
State 1: <Initial predicate>   label = <<"pending", "pending">>   owners = <<{}, {}>>
State 2: <Read>                w1 reads "pending"
State 3: <Read>                w2 reads "pending"
State 4: <StaleClaim>          label = <<"running", "pending">>   owners = <<{"w1"}, {}>>
State 5: <StaleClaim>          owners = <<{"w1", "w2"}, {}>>      (NoDoubleClaim violated)
```

Both workers passed the check because both read before either wrote. `claimTarget` does exactly
this: it calls `ViewIssue`, tests the labels, then calls `EditLabels`. Nothing in that window is
atomic.

The single-host configuration is safe because `Run` takes a host lock and refuses to start a second
instance (`internal/worker/worker.go:125`). That lock is per host, not per repository. Do not run the
worker on two hosts against the same repository while both watch the same issues.

`NoGate.cfg` sets `VerifyRequired = FALSE`, which is what a profile that lost its `verify_commands`
looks like. `GateBeforeDone` cannot catch it, because that invariant is guarded by `VerifyRequired`
and turns vacuous. The unconditional `DonePassedGate` fails in twelve states instead:

```
Error: Invariant DonePassedGate is violated.
12 states generated, 12 distinct states found, 9 states left on queue.
```

That is why the guard against a dropped gate is two-sided: this model check shows the gate is what
keeps `done` honest, and TestUngatedProfileFailsBeforeRunningTheAgent in `internal/worker/worker_test.go` proves the worker never starts an agent for a non-investigate task whose profile has no `verify_commands`: the issue fails with an explicit message instead of finishing unverified.

## Run it

```bash
make model         # fetch the jar when missing, then expect: No error has been found.
make model-teeth   # expect: Invariant NoDoubleClaim is violated. (this is a pass)
go test ./internal/model/   # all three checks; skips without java, fails on a bad jar digest
```

Inputs:

- `JAVA` points at a Java 11 or later binary (default `java`).
- `TLA2TOOLS` points at a `tla2tools.jar` and takes precedence over `.cache/tla2tools.jar`.

The cached jar is pinned to release `v1.7.4` with
`sha256:936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88`. `make model` fetches the jar, and the Go test fails when the cached digest does not match.

## What it does not prove

- **The model is not the code.** A label move in the model and an `EditLabels` call in Go are kept
  in step by hand. Change one and check the other.
- **No liveness.** The model does not prove that every claimed issue finishes. Recovery is an
  action, not a 5-minute timer.
- **No agent behavior.** The model assumes the gate either passes or the issue fails. It says
  nothing about whether `verify_commands` are good gates.
- **Bounded.** Two issues and two workers. More constants mean more states; raise them in the
  `.cfg` file and watch the run time.
- **No GitHub semantics.** Duplicate label writes, rate limits, and partial failures are outside the
  model.

## When to extend the model

Add an action here only when a new label move appears in `internal/worker/worker.go`. Add a property
when a failure would be silent: a wrong terminal label, an owner that keeps writing after a pause, or
a resume that skips the gate. Keep the mapping table above current; it is the only link between the
model and the code.