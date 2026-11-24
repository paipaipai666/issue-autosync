# Formal model of the issue label machine

`IssueAutomation.tla` is a TLA+ model of one thing: how a worker moves an issue through its
labels, and how the lease keeps two hosts off the same issue. TLC, the TLA+ model checker, explores
every interleaving and reports a counterexample trace when a property breaks.

This is a gate for the design, not for the code. The model is small on purpose. It keeps the label
writes, the read-then-write gap in `claimTarget`, and the lease ref. It drops git plumbing, `gh`,
and the agent.

## What the model mirrors

| Model action | Code | Label move |
| --- | --- | --- |
| `LeaseClaim` | `AcquireLease` creates `refs/heads/auto/lease/issue-N`, `internal/worker/worker.go:471` | pending → running |
| `LeaseTakeover` | `AcquireLease` after the deadline, `internal/workspace/lease.go` | running → running, new owner |
| `ExpireLease` | the deadline passing with no release | none |
| `AtomicClaim` / `StaleClaim` | `claimTarget` in `internal/worker/worker.go:1020`, used only when no lease | pending → running |
| `Resume` | `Run` when a maintainer reply exists | needsHuman → running |
| `RunGate` | `runVerifyGate` before review | no label move |
| `Finish` | `labels(add=Done, remove=Running)` after the fenced push | running → done |
| `Fail` | `failTarget` | running → failed |
| `AskDecision` | `labels(add=NeedsHuman, remove=Running\|Done)` | running → needsHuman |
| `Crash` | host dies with the running label set | none, owner lost |
| `RecoverStale` | `recoverStaleRunning` | running → failed |

## The fence

`Finish`, `Fail`, and `AskDecision` carry `LeaseEnabled => lease[i] = w`. That conjunct is the
fence: a worker whose lease was taken over cannot land anything. The code enforces it with an
atomic push in `PushBranchFenced` (`internal/workspace/lease.go`): the branch and a lease commit
that descends from the held sha are pushed together, so if another worker moved the lease first,
the remote rejects the whole push and the branch never appears.

Git cannot check an unrelated ref with `--force-with-lease`, which is why the fence is two refs in
one atomic push instead of one guarded ref.

## Properties

`IssueAutomation.cfg` checks these on a bounded model of two issues and two workers:

| Property | Question it answers |
| --- | --- |
| `TypeOK` | every action keeps the state well-formed |
| `NoDoubleClaim` | can two workers own one issue? |
| `RunningHasOwner` | can a running label outlive its owner, except after a crash? |
| `GateBeforeDone` | can an issue be done without the gate passing? |
| `DonePassedGate` | can any configuration finish an issue without a gate? |
| `PausedIsAnnounced` | can an issue wait for a human without saying so? |
| `OwnerMatchesLabel` | can a finished issue still be owned? |
| `FailedIsNotPaused` | can a failed issue look resumable? |
| `LeaseMatchesRun` | can a lease outlive the running label it protects? |

`Leased.cfg` runs the same properties with `SingleWorkerHost = FALSE` and `LeaseEnabled = TRUE`,
which is the deployment the lease exists for. It passes:

```
Model checking completed. No error has been found.
5963285 states generated, 887364 distinct states found, 0 states left on queue.
```

`IssueAutomation.cfg` (single host, lease on) reaches the same numbers.

## The model has teeth

A green check means nothing if the model cannot fail.

`MultiHost.cfg` sets `SingleWorkerHost = FALSE` and `LeaseEnabled = FALSE`, which is the real
configuration when two hosts watch one repository without the lease. TLC finds the double claim in
five states:

```
State 1: <Initial predicate>   label = <<"pending", "pending">>   owners = <<{}, {}>>
State 2: <Read>                w1 reads "pending"
State 3: <Read>                w2 reads "pending"
State 4: <StaleClaim>          label = <<"running", "pending">>   owners = <<{"w1"}, {}>>
State 5: <StaleClaim>          owners = <<{"w1", "w2"}, {}>>      (NoDoubleClaim violated)
```

Both workers passed the check because both read before either wrote. `claimTarget` does exactly
this: it calls `ViewIssue`, tests the labels, then calls `EditLabels`. Nothing in that window is
atomic. That is why the lease, not the label, decides ownership.

`NoGate.cfg` sets `VerifyRequired = FALSE`, which is what a profile that lost its `verify_commands`
looks like. `GateBeforeDone` cannot catch it, because that invariant is guarded by `VerifyRequired`
and turns vacuous. The unconditional `DonePassedGate` fails in twelve states instead:

```
Error: Invariant DonePassedGate is violated.
12 states generated, 12 distinct states found, 9 states left on queue.
```

That is why the guard against a dropped gate is two-sided: this model check shows the gate is what
keeps `done` honest, and `TestUngatedProfileFailsBeforeRunningTheAgent` in
`internal/worker/worker_test.go` proves the worker never starts an agent for a non-investigate task
whose profile has no `verify_commands`: the issue fails with an explicit message instead of
finishing unverified.

## What it does not prove

- The lease TTL is a wall-clock assumption. A clock that jumps can free a live lease early; the
  fence still stops the superseded worker from landing, but the issue can be worked twice.
- `LeaseTakeover` models a dead holder. A live holder that is superseded is stopped by the fence,
  not by the TTL.
- The worktree is not modelled: two workers can both write files, and only the push decides.
- Rate limits, merge conflicts, and GitHub API failures are outside the model.

## The workflow interpreter (`WorkflowControl.tla`)

`IssueAutomation.tla` models who owns an issue. `WorkflowControl.tla` models the other half: given a
node list the user wrote, what must be true before the engine lands it.

| Flag | Meaning |
| --- | --- |
| `gate` | a gate node has passed since the tree last changed |
| `treeMoved` | an agent node may have edited the work tree after that pass |
| `approved` | an approval node was answered |
| `landed` | the workflow reached `outcome: draft_pr` |

`Land` is the only success transition and it is guarded by `CheckGate => gate` and
`CheckFresh => ~treeMoved`. The two invariants are unconditional, so a config that drops a guard
cannot make them vacuously true:

| Config | Expected result |
| --- | --- |
| `WorkflowControl.cfg` (`CheckGate`, `CheckFresh` both true) | no error, 329 states generated |
| `WorkflowStaleGate.cfg` (`CheckFresh = FALSE`) | `Invariant LandedNeedsFreshGate is violated` |
| `WorkflowNoGate.cfg` (`CheckGate = FALSE`) | `Invariant LandedNeedsGreenGate is violated` |

What this buys: a user-authored `loop` cannot reach a PR by editing the tree after the last green
gate, because landing re-checks the digest — the model fails if that check is removed. What it does
not prove: the *shape* of the node list (that is `internal/workflow.Validate`, which rejects an
unstateable workflow before it runs) and the interpreter's mechanics (that is
`internal/workflow/exec_test.go`).

## Run it

```bash
make model         # three passing configs; expect: No error has been found.
make model-teeth   # four failing configs; expect those violations (that is a pass)
go test ./internal/model/   # all checks; skips without java, fails on a bad jar digest
```