------------------------- MODULE ProjectorRefinalize -------------------------
(***************************************************************************)
(* The refinalize writer and its sibling projector row (#12040, #11185).  *)
(* One active generation of one scope has two projector rows: the         *)
(* canonical row and the 'refinalize_' row that refinalizeScopeProjections-*)
(* Query (rebuild/reset/refinalize.go) inserts or re-opens. Both rows     *)
(* carry the same scope_id, generation_id and lease_owner literal, so only *)
(* work_item_id tells them apart. This module checks that the projector    *)
(* fence stays sound with two rows per generation; ProjectorGeneration    *)
(* models the rest of the queue with one row per generation.              *)
(*                                                                         *)
(*  Claim      claimProjectorWorkQuery: a ready row (pending, retrying, or*)
(*             claimed with an expired lease) of a scope with no other    *)
(*             live lease; attempt_count + 1. In the same statement       *)
(*             locked_claim_siblings moves every other expired claim of   *)
(*             the scope to retrying, so its holder is refused.           *)
(*  Heartbeat/Ack  heartbeatProjectorWorkQuery / ackProjectorWorkItemQuery:*)
(*             every row matching the fence. After #11185 the fence names  *)
(*             work_item_id (FencedRows); before it, the generation's rows *)
(*             with the same attempt_count (MutantRefinalizeGeneration-   *)
(*             Fence keeps that trace red).                                *)
(*  Reproject  reprojectReopenedCTE on the canonical row: a terminal row  *)
(*             keeps GREATEST(attempt_count, 1), an expired claim keeps   *)
(*             its count.                                                  *)
(*  Refinalize refinalizeScopeProjectionsQuery: inserts the sibling at    *)
(*             attempt 0, or re-opens it to pending. After #11185 the     *)
(*             re-open no longer assigns attempt_count. It does not check *)
(*             for a live lease, so a rerun displaces a live holder until *)
(*             that holder's next heartbeat (accepted, documented in the  *)
(*             #11185 ruling); the fence then rejects the old holder.     *)
(*                                                                         *)
(* Properties: NoDoubleClaim ((a) at most one worker holds a claim a      *)
(* row's fence accepts, (b) at most one row of the scope has a live       *)
(* lease), StaleWriteNeverAccepted (a heartbeat or ack lands only on the  *)
(* row the worker claimed, from that row's newest claim; ghost epochs are *)
(* the ground truth) and AttemptNeverLowered.                             *)
(*                                                                         *)
(* Abstracted away: the generation lifecycle, supersession, retry/fail,   *)
(* admission budgets, the scope claim fence; the lease is one app-clock   *)
(* flag per row. The claim is one step (snapshot vs lock is              *)
(* ProjectorGeneration's concern), so the sibling reclaim never skips a   *)
(* locked row here. Claim order (reclaim rank, then age) is not modelled: *)
(* any ready row may be claimed, a superset of what the SQL picks, so a   *)
(* counterexample here is not by itself proof that the SQL can run it.    *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS Workers, MaxStalls, MaxCrashes, MaxReprojects, MaxRefinalizes

None == "none"
Rows == {"canon", "refin"}

VARIABLES
    status,   \* fact_work_items.status per row, or "absent"
    attempt,  \* attempt_count
    expired,  \* claim_until <= $1
    phase,    \* worker phase: "idle" or "held"
    target,   \* row the worker claimed
    wTok,     \* attempt_count the worker's claim returned
    wEpoch,   \* ghost: claim epoch the worker holds
    rowEpoch, \* ghost: epoch of the row's newest claim
    epoch,    \* ghost: claims so far
    stale,    \* ghost: the queue accepted a write the worker had no claim to
    budget    \* environment budgets

vars == <<status, attempt, expired, phase, target, wTok, wEpoch, rowEpoch,
          epoch, stale, budget>>

Init ==
    /\ status = [r \in Rows |-> IF r = "canon" THEN "pending" ELSE "absent"]
    /\ attempt = [r \in Rows |-> 0]
    /\ expired = [r \in Rows |-> FALSE]
    /\ phase = [w \in Workers |-> "idle"]
    /\ target = [w \in Workers |-> None]
    /\ wTok = [w \in Workers |-> 0]
    /\ wEpoch = [w \in Workers |-> 0]
    /\ rowEpoch = [r \in Rows |-> 0]
    /\ epoch = 0
    /\ stale = FALSE
    /\ budget = [stall |-> MaxStalls, crash |-> MaxCrashes,
                 reproject |-> MaxReprojects, refinalize |-> MaxRefinalizes]

LiveLease(r) == status[r] = "claimed" /\ ~expired[r]
Ready(r) ==
    status[r] \in {"pending", "retrying"} \/ (status[r] = "claimed" /\ expired[r])

\* locked_claim_siblings / reclaimed_claim_siblings: what the claim leaves on
\* another row of the scope.
SiblingStatus(q) ==
    IF status[q] = "claimed" /\ expired[q] THEN "retrying" ELSE status[q]

Claim(w, r) ==
    /\ phase[w] = "idle"
    /\ Ready(r)
    /\ \A q \in Rows \ {r} : ~LiveLease(q)
    /\ status' = [q \in Rows |-> IF q = r THEN "claimed" ELSE SiblingStatus(q)]
    /\ attempt' = [attempt EXCEPT ![r] = @ + 1]
    /\ expired' = [expired EXCEPT ![r] = FALSE]
    /\ phase' = [phase EXCEPT ![w] = "held"]
    /\ target' = [target EXCEPT ![w] = r]
    /\ wTok' = [wTok EXCEPT ![w] = attempt[r] + 1]
    /\ epoch' = epoch + 1
    /\ wEpoch' = [wEpoch EXCEPT ![w] = epoch + 1]
    /\ rowEpoch' = [rowEpoch EXCEPT ![r] = epoch + 1]
    /\ UNCHANGED <<stale, budget>>

\* The rows a holder's heartbeat or ack matches: work_item_id = $id AND
\* lease_owner = $owner AND attempt_count = $attempt AND status IN
\* ('claimed', 'running').
FencedRows(w) ==
    {r \in Rows : r = target[w] /\ status[r] = "claimed" /\ attempt[r] = wTok[w]}

Owns(w, r) == r = target[w] /\ wEpoch[w] = rowEpoch[r]

Release(w) ==
    /\ phase' = [phase EXCEPT ![w] = "idle"]
    /\ target' = [target EXCEPT ![w] = None]

Heartbeat(w) ==
    /\ phase[w] = "held"
    /\ LET m == FencedRows(w) IN
        IF m = {}
        THEN /\ Release(w)
             /\ UNCHANGED <<status, attempt, expired, wTok, wEpoch, rowEpoch,
                            epoch, stale, budget>>
        ELSE /\ expired' = [r \in Rows |-> IF r \in m THEN FALSE ELSE expired[r]]
             /\ stale' = (stale \/ \E r \in m : ~Owns(w, r))
             /\ UNCHANGED <<status, attempt, phase, target, wTok, wEpoch,
                            rowEpoch, epoch, budget>>

Ack(w) ==
    /\ phase[w] = "held"
    /\ LET m == FencedRows(w) IN
        /\ status' = [r \in Rows |-> IF r \in m THEN "succeeded" ELSE status[r]]
        /\ stale' = (stale \/ \E r \in m : ~Owns(w, r))
    /\ Release(w)
    /\ UNCHANGED <<attempt, expired, wTok, wEpoch, rowEpoch, epoch, budget>>

Crash(w) ==
    /\ phase[w] = "held" /\ budget.crash > 0
    /\ Release(w)
    /\ budget' = [budget EXCEPT !.crash = @ - 1]
    /\ UNCHANGED <<status, attempt, expired, wTok, wEpoch, rowEpoch, epoch, stale>>

Stall(r) ==
    /\ LiveLease(r) /\ budget.stall > 0
    /\ expired' = [expired EXCEPT ![r] = TRUE]
    /\ budget' = [budget EXCEPT !.stall = @ - 1]
    /\ UNCHANGED <<status, attempt, phase, target, wTok, wEpoch, rowEpoch,
                   epoch, stale>>

AbandonedExpire(r) ==
    /\ LiveLease(r)
    /\ ~\E w \in Workers : phase[w] = "held" /\ Owns(w, r)
    /\ expired' = [expired EXCEPT ![r] = TRUE]
    /\ UNCHANGED <<status, attempt, phase, target, wTok, wEpoch, rowEpoch,
                   epoch, stale, budget>>

\* reprojectReopenedCTE after #11185 (see ProjectorGeneration).
Reproject ==
    /\ budget.reproject > 0
    /\ status["canon"] = "succeeded" \/ (status["canon"] = "claimed" /\ expired["canon"])
    /\ status' = [status EXCEPT !["canon"] = "pending"]
    /\ attempt' = [attempt EXCEPT !["canon"] =
                     IF status["canon"] = "succeeded" /\ @ < 1 THEN 1 ELSE @]
    /\ budget' = [budget EXCEPT !.reproject = @ - 1]
    /\ UNCHANGED <<expired, phase, target, wTok, wEpoch, rowEpoch, epoch, stale>>

\* The attempt_count the re-enqueue leaves: INSERT at 0 (attempt is 0 while
\* the row is absent), and ON CONFLICT does not assign it (#11185).
RefinalizeAttempt == attempt["refin"]

\* refinalizeScopeProjectionsQuery after #11185: INSERT, or ON CONFLICT
\* re-open to pending from any status. Clearing claim_until makes the row
\* claimable at once.
Refinalize ==
    /\ budget.refinalize > 0
    /\ status' = [status EXCEPT !["refin"] = "pending"]
    /\ expired' = [expired EXCEPT !["refin"] = FALSE]
    /\ attempt' = [attempt EXCEPT !["refin"] = RefinalizeAttempt]
    /\ budget' = [budget EXCEPT !.refinalize = @ - 1]
    /\ UNCHANGED <<phase, target, wTok, wEpoch, rowEpoch, epoch, stale>>

Next ==
    \/ \E w \in Workers :
        \/ \E r \in Rows : Claim(w, r)
        \/ Heartbeat(w) \/ Ack(w) \/ Crash(w)
    \/ \E r \in Rows : Stall(r) \/ AbandonedExpire(r)
    \/ Reproject \/ Refinalize

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
TypeOK ==
    /\ status \in [Rows -> {"absent", "pending", "retrying", "claimed", "succeeded"}]
    /\ phase \in [Workers -> {"idle", "held"}]
    /\ target \in [Workers -> Rows \cup {None}]

NoDoubleClaim ==
    /\ \A r \in Rows :
          Cardinality({w \in Workers : phase[w] = "held" /\ r \in FencedRows(w)}) <= 1
    /\ Cardinality({r \in Rows : LiveLease(r)}) <= 1

StaleWriteNeverAccepted == ~stale

AttemptNeverLowered ==
    [][\A r \in Rows : attempt'[r] >= attempt[r]]_vars
=============================================================================
