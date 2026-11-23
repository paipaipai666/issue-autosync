-------------------------- MODULE IssueAutomation --------------------------
\* A model of how the worker moves one GitHub issue through its labels.
\* The code it models lives in internal/worker/worker.go:
\*   claim            claimTarget: ViewIssue, test labels, then EditLabels
\*   lease            claimLease: create refs/heads/auto/lease/issue-N or take it over
\*   gate             runVerifyGate before review
\*   landing          PushBranchIn: push with --force-with-lease against the lease
\*   done             labels(issue, add=Done,   remove=Running)
\*   failed           failTarget -> labels(issue, add=Failed, remove=Running)
\*   needs-human      labels(issue, add=NeedsHuman, remove=Running|Done)
\*   stale recovery   recoverStaleRunning -> labels(add=Failed, remove=Running|NeedsHuman)
\*
\* The model is deliberately small. It keeps the label writes, the lease, and
\* the read-then-write gap; it drops the git, gh and agent calls.
EXTENDS Naturals, TLC, FiniteSets

CONSTANTS
  Issues,           \* set of issue numbers, for example {1, 2}
  Workers,          \* set of worker identities, for example {"w1", "w2"}
  SingleWorkerHost, \* TRUE: a host lock serialises claim; FALSE: two hosts race
  VerifyRequired,   \* TRUE: no profile without verify_commands is configured
  LeaseEnabled      \* TRUE: a claim first wins an atomic lease ref

Statuses == {"pending", "running", "needsHuman", "done", "failed"}
Terminal == {"done", "failed"}
NONE     == "none"

VARIABLES
  label,      \* label[i]: the status the issue carries on GitHub
  owners,     \* owners[i]: workers that believe they own issue i
  observed,   \* observed[w][i]: the label worker w last read
  lease,      \* lease[i]: the worker holding the lease ref, or NONE
  expired,    \* expired[i]: the lease outlived its deadline and may be taken over
  gatePassed, \* gatePassed[i]: the deterministic gate passed for issue i
  decided,    \* decided[i]: a decision request was posted for issue i
  crashed,    \* crashed[i]: the running owner died without finishing
  replied     \* replied[i]: a maintainer answered the open decision request

vars == <<label, owners, observed, lease, expired, gatePassed, decided, crashed, replied>>

TypeOK ==
  /\ label      \in [Issues -> Statuses]
  /\ owners     \in [Issues -> SUBSET Workers]
  /\ observed   \in [Workers -> [Issues -> Statuses \cup {NONE}]]
  /\ lease      \in [Issues -> Workers \cup {NONE}]
  /\ expired    \in [Issues -> BOOLEAN]
  /\ gatePassed \in [Issues -> BOOLEAN]
  /\ decided    \in [Issues -> BOOLEAN]
  /\ crashed    \in [Issues -> BOOLEAN]
  /\ replied    \in [Issues -> BOOLEAN]

Init ==
  /\ label      = [i \in Issues |-> "pending"]
  /\ owners     = [i \in Issues |-> {}]
  /\ observed   = [w \in Workers |-> [i \in Issues |-> NONE]]
  /\ lease      = [i \in Issues |-> NONE]
  /\ expired    = [i \in Issues |-> FALSE]
  /\ gatePassed = [i \in Issues |-> FALSE]
  /\ decided    = [i \in Issues |-> FALSE]
  /\ crashed    = [i \in Issues |-> FALSE]
  /\ replied    = [i \in Issues |-> FALSE]

\* claimTarget reads the issue, then writes the label. This action is what
\* makes the claim race possible: the label can change after the read.
Read(w, i) ==
  /\ observed[w][i] # label[i]
  /\ observed' = [observed EXCEPT ![w] = [observed[w] EXCEPT ![i] = label[i]]]
  /\ UNCHANGED <<label, owners, lease, expired, gatePassed, decided, crashed, replied>>

\* A lease ref is created with a non-forced push, so GitHub accepts exactly one
\* creator: the second push is rejected before the agent runs. Winners then
\* write the label, which no longer decides ownership.
LeaseClaim(w, i) ==
  /\ LeaseEnabled
  /\ lease[i] = NONE
  /\ label[i] = "pending"
  /\ owners[i] = {}
  /\ label'   = [label   EXCEPT ![i] = "running"]
  /\ owners'  = [owners  EXCEPT ![i] = {w}]
  /\ lease'   = [lease   EXCEPT ![i] = w]
  /\ expired' = [expired EXCEPT ![i] = FALSE]
  /\ UNCHANGED <<observed, gatePassed, decided, crashed, replied>>

\* The holder died, its deadline passed, and another worker replaces the lease
\* with --force-with-lease, which only succeeds against the sha it read.
LeaseTakeover(w, i) ==
  /\ LeaseEnabled
  /\ lease[i] \in Workers
  /\ lease[i] # w
  /\ expired[i]
  /\ label'   = [label   EXCEPT ![i] = "running"]
  /\ owners'  = [owners  EXCEPT ![i] = {w}]
  /\ lease'   = [lease   EXCEPT ![i] = w]
  /\ expired' = [expired EXCEPT ![i] = FALSE]
  /\ crashed' = [crashed EXCEPT ![i] = FALSE]
  /\ UNCHANGED <<observed, gatePassed, decided, replied>>

\* Time passes on the lease. The holder may still be alive; fencing below is
\* what stops a superseded holder from landing anything.
ExpireLease(i) ==
  /\ LeaseEnabled
  /\ lease[i] \in Workers
  /\ ~expired[i]
  /\ expired' = [expired EXCEPT ![i] = TRUE]
  /\ UNCHANGED <<label, owners, observed, lease, gatePassed, decided, crashed, replied>>

\* One host runs one worker at a time, and max_concurrency never gives two
\* goroutines the same issue. Claim compares against the label itself, so two
\* claims cannot both succeed.
AtomicClaim(w, i) ==
  /\ SingleWorkerHost
  /\ ~LeaseEnabled
  /\ label[i] = "pending"
  /\ owners[i] = {}
  /\ label'  = [label  EXCEPT ![i] = "running"]
  /\ owners' = [owners EXCEPT ![i] = {w}]
  /\ UNCHANGED <<observed, lease, expired, gatePassed, decided, crashed, replied>>

\* Two hosts have no shared lock. Each claims from its own reading, so both
\* can pass the test when both read "pending" before either wrote.
StaleClaim(w, i) ==
  /\ ~SingleWorkerHost
  /\ ~LeaseEnabled
  /\ observed[w][i] = "pending"
  /\ label[i] \notin { "done", "failed" }
  /\ label'  = [label  EXCEPT ![i] = "running"]
  /\ owners' = [owners EXCEPT ![i] = owners[i] \cup {w}]
  /\ UNCHANGED <<observed, lease, expired, gatePassed, decided, crashed, replied>>

\* The deterministic gate runs on the worktree and records evidence.
RunGate(w, i) ==
  /\ label[i] = "running"
  /\ w \in owners[i]
  /\ ~gatePassed[i]
  /\ gatePassed' = [gatePassed EXCEPT ![i] = TRUE]
  /\ UNCHANGED <<label, owners, observed, lease, expired, decided, crashed, replied>>

\* Done is only allowed after the gate passed, when a gate is required, and
\* only for the current lease holder. That second conjunct is the fencing: the
\* landing push carries --force-with-lease, so a superseded holder is rejected.
Finish(w, i) ==
  /\ label[i] = "running"
  /\ w \in owners[i]
  /\ (LeaseEnabled => lease[i] = w)
  /\ (VerifyRequired => gatePassed[i])
  /\ label'  = [label  EXCEPT ![i] = "done"]
  /\ owners' = [owners EXCEPT ![i] = {}]
  /\ lease'  = [lease  EXCEPT ![i] = NONE]
  /\ UNCHANGED <<observed, expired, gatePassed, decided, crashed, replied>>

Fail(w, i) ==
  /\ label[i] = "running"
  /\ w \in owners[i]
  /\ (LeaseEnabled => lease[i] = w)
  /\ label'  = [label  EXCEPT ![i] = "failed"]
  /\ owners' = [owners EXCEPT ![i] = {}]
  /\ lease'  = [lease  EXCEPT ![i] = NONE]
  /\ UNCHANGED <<observed, expired, gatePassed, decided, crashed, replied>>

\* The agent cannot pick an option that needs a human, so it posts a decision
\* and stops. The label records that a human is needed.
AskDecision(w, i) ==
  /\ label[i] = "running"
  /\ w \in owners[i]
  /\ (LeaseEnabled => lease[i] = w)
  /\ label'   = [label   EXCEPT ![i] = "needsHuman"]
  /\ decided' = [decided EXCEPT ![i] = TRUE]
  /\ replied' = [replied EXCEPT ![i] = FALSE]
  /\ owners'  = [owners  EXCEPT ![i] = {}]
  /\ lease'   = [lease   EXCEPT ![i] = NONE]
  /\ UNCHANGED <<observed, expired, gatePassed, crashed>>

\* A maintainer replies on the issue. The next run claims it again.
MaintainerReply(i) ==
  /\ label[i] = "needsHuman"
  /\ replied' = [replied EXCEPT ![i] = TRUE]
  /\ UNCHANGED <<label, owners, observed, lease, expired, gatePassed, decided, crashed>>

\* The paused issue is claimed again with the answer in hand. Resume keeps the
\* label move in one step: needsHuman out, running in.
Resume(w, i) ==
  /\ label[i] = "needsHuman"
  /\ replied[i]
  /\ owners[i] = {}
  /\ (LeaseEnabled => lease[i] = NONE)
  /\ label'  = [label  EXCEPT ![i] = "running"]
  /\ owners' = [owners EXCEPT ![i] = {w}]
  /\ lease'  = [lease  EXCEPT ![i] = IF LeaseEnabled THEN w ELSE lease[i]]
  /\ UNCHANGED <<observed, expired, gatePassed, decided, crashed, replied>>

\* The host dies with the running label still set. Nothing owns the issue now,
\* but the lease ref survives until its deadline.
Crash(w, i) ==
  /\ label[i] = "running"
  /\ w \in owners[i]
  /\ owners'  = [owners  EXCEPT ![i] = owners[i] \ {w}]
  /\ crashed' = [crashed EXCEPT ![i] = TRUE]
  /\ UNCHANGED <<label, observed, lease, expired, gatePassed, decided, replied>>

\* The stale sweep turns an ownerless running issue into a failure.
RecoverStale(i) ==
  /\ label[i] = "running"
  /\ owners[i] = {}
  /\ crashed[i]
  /\ label'  = [label  EXCEPT ![i] = "failed"]
  /\ lease'  = [lease  EXCEPT ![i] = NONE]
  /\ UNCHANGED <<owners, observed, expired, gatePassed, decided, crashed, replied>>

\* Every issue reached a terminal label, so the worker idles. Without this
\* action TLC reports the idle state as a deadlock.
AllTerminal == \A i \in Issues: label[i] \in Terminal

Terminate ==
  /\ AllTerminal
  /\ UNCHANGED vars

Next ==
  \/ \E w \in Workers, i \in Issues:
       LeaseClaim(w, i) \/ LeaseTakeover(w, i) \/ AtomicClaim(w, i) \/ StaleClaim(w, i)
       \/ Read(w, i) \/ RunGate(w, i) \/ Finish(w, i) \/ Fail(w, i)
       \/ AskDecision(w, i) \/ Crash(w, i) \/ Resume(w, i)
  \/ \E i \in Issues:
       ExpireLease(i) \/ MaintainerReply(i) \/ RecoverStale(i)
  \/ Terminate

Spec == Init /\ [][Next]_vars

\* ---------------------------------------------------------------- safety --

\* No issue has two owners at the same time.
NoDoubleClaim == \A i \in Issues: Cardinality(owners[i]) <= 1

\* A running label always names an owner, unless the owner crashed and the
\* stale sweep has not run yet. That exception is the real 5-minute window.
RunningHasOwner ==
  \A i \in Issues: (label[i] = "running" /\ ~crashed[i]) => owners[i] # {}

\* A finished issue passed the gate when a gate is required.
GateBeforeDone ==
  \A i \in Issues: (label[i] = "done" /\ VerifyRequired) => gatePassed[i]

\* A finished issue passed the gate, with no assumption about configuration.
\* A deployment that drops verify_commands makes VerifyRequired false, and this
\* invariant then fails: that is the property the missing gate costs.
DonePassedGate ==
  \A i \in Issues: label[i] = "done" => gatePassed[i]

\* A paused issue recorded why a human is needed.
PausedIsAnnounced ==
  \A i \in Issues: label[i] = "needsHuman" => decided[i]

\* Only a running label can be owned; a finished issue is never owned.
OwnerMatchesLabel ==
  \A i \in Issues:
    /\ (owners[i] # {}) => label[i] = "running"
    /\ label[i] \in Terminal => owners[i] = {}

\* A failed issue carries no owner, so a later sweep cannot resume it by
\* accident. `decided` and `replied` are history, not current state.
FailedIsNotPaused ==
  \A i \in Issues: label[i] = "failed" => owners[i] = {}

\* A lease exists only while the issue is being worked on. Releasing it before
\* the label leaves `running`, or holding it after a terminal label, would let
\* a second worker in while the first still writes.
LeaseMatchesRun ==
  \A i \in Issues: lease[i] # NONE => label[i] = "running"

=============================================================================