---- MODULE WorkflowControl ----
EXTENDS Naturals, TLC

\* An abstract model of the workflow interpreter's landing rules.
\* The node list itself is not modelled: what matters is that landing is
\* guarded, so the model keeps one flag per precondition instead of a tree.
CONSTANTS MaxIterations, CheckGate, CheckFresh

VARIABLES gate, treeMoved, approved, landed, iteration, running, paused

vars == <<gate, treeMoved, approved, landed, iteration, running, paused>>

TypeOK ==
    /\ gate \in BOOLEAN
    /\ treeMoved \in BOOLEAN
    /\ approved \in BOOLEAN
    /\ landed \in BOOLEAN
    /\ iteration \in 0..MaxIterations
    /\ running \in BOOLEAN
    /\ paused \in BOOLEAN

Init ==
    /\ gate = FALSE
    /\ treeMoved = TRUE
    /\ approved = FALSE
    /\ landed = FALSE
    /\ iteration = 0
    /\ running = TRUE
    /\ paused = FALSE

\* An agent node may change the work tree, which invalidates the last green gate.
Agent ==
    /\ running
    /\ ~paused
    /\ ~landed
    /\ treeMoved' = TRUE
    /\ UNCHANGED <<gate, approved, landed, iteration, running, paused>>

\* A gate that passes records the digest it verified.
GatePass ==
    /\ running
    /\ ~paused
    /\ ~landed
    /\ gate' = TRUE
    /\ treeMoved' = FALSE
    /\ UNCHANGED <<approved, landed, iteration, running, paused>>

\* A gate that fails leaves the tree state alone and does not clear an earlier pass.
GateFail ==
    /\ running
    /\ ~paused
    /\ ~landed
    /\ gate' = FALSE
    /\ UNCHANGED <<treeMoved, approved, landed, iteration, running, paused>>

\* An approval node is the only source of approval.
Approve ==
    /\ running
    /\ ~paused
    /\ ~landed
    /\ approved' = TRUE
    /\ UNCHANGED <<gate, treeMoved, landed, iteration, running, paused>>

\* Every loop pass is bounded by MaxIterations.
LoopIteration ==
    /\ running
    /\ ~paused
    /\ ~landed
    /\ iteration < MaxIterations
    /\ iteration' = iteration + 1
    /\ UNCHANGED <<gate, treeMoved, approved, landed, running, paused>>

\* Landing is the only terminal success transition, and it checks the guards.
Land ==
    /\ running
    /\ ~paused
    /\ ~landed
    /\ (CheckGate => gate)
    /\ (CheckFresh => ~treeMoved)
    /\ landed' = TRUE
    /\ running' = FALSE
    /\ UNCHANGED <<gate, treeMoved, approved, iteration, paused>>

Pause ==
    /\ running
    /\ ~landed
    /\ ~paused
    /\ paused' = TRUE
    /\ UNCHANGED <<gate, treeMoved, approved, landed, iteration, running>>

Finish ==
    /\ running
    /\ ~landed
    /\ running' = FALSE
    /\ UNCHANGED <<gate, treeMoved, approved, landed, iteration, paused>>

Terminate ==
    /\ ~running
    /\ UNCHANGED vars

Next ==
    \/ Agent
    \/ GatePass
    \/ GateFail
    \/ Approve
    \/ LoopIteration
    \/ Land
    \/ Pause
    \/ Finish
    \/ Terminate

Spec == Init /\ [][Next]_vars

\* Landing implies a green gate that has not been invalidated by a later edit.
LandedNeedsGreenGate == landed => gate
LandedNeedsFreshGate == landed => gate /\ ~treeMoved

\* A run that lands never leaves an agent holding the tree afterwards, because
\* Land stops the run: this is the fencing rule, expressed on the control level.
LandedIsFinal == landed => ~running

====