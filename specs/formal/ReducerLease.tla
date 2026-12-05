---------------------------- MODULE ReducerLease ----------------------------
(***************************************************************************)
(* Reducer work-item claim, lease, ack, replay and dead-letter transitions *)
(* (#12040). Each action names the SQL it models; the model follows what   *)
(* the statements do, not what we would like them to do.                  *)
(*                                                                         *)
(*  ClaimSnapshot/ClaimCommit  claimReducerWorkQuery, split at the lock:   *)
(*      the conflict-key NOT EXISTS guard reads the statement snapshot,    *)
(*      FOR UPDATE SKIP LOCKED re-checks only the locked row (EvalPlanQual)*)
(*      and fact_work_items_reducer_live_lease_uniq (migration 005) rejects*)
(*      a second claimed/running row on one conflict key with 23505.       *)
(*      last_attempt_at = CASE WHEN old < $1 THEN $1 ELSE old + 1us END,   *)
(*      so the fence token strictly increases on every claim.             *)
(*  Heartbeat   heartbeatReducerWorkQuery (reducer_queue_leases.go)        *)
(*  Ack         ackReducerWorkQuery + the migration 093/365 trigger that   *)
(*              turns a flagged succeeded ACK back into pending            *)
(*  Retry/Fail  retryReducerWorkQuery / failReducerWorkQuery; the trigger  *)
(*              clears cross_scope_replay_required on both                 *)
(*  ScheduleReplay  scheduleWorkloadMaterializationFencedReplayQuery       *)
(*              (reducer_queue_ack.go): succeeded -> pending, claimed ->   *)
(*              flag; dead_letter is not matched                           *)
(*  RecoveryReplay  replayFailedWorkItemsTemplate: dead_letter -> pending  *)
(*                                                                         *)
(* Two clocks. The claim compares claim_until with the claimer's app clock *)
(* ($1); heartbeat, ack, retry and fail compare it with the database clock *)
(* (clock_timestamp()). appExp and dbExp are the two views of one lease;   *)
(* either can lapse first, which is bounded clock skew in both directions. *)
(*                                                                         *)
(* Properties, fixed before the first TLC run:                            *)
(*  NoDoubleClaim: (a) at most one worker holds a claim on a row that the  *)
(*      row's SQL fence would accept; (b) at most one row per conflict key *)
(*      is claimed.                                                        *)
(*  FencingMonotonic: (a) StaleWriteNeverAccepted, the queue accepts a     *)
(*      heartbeat, ack, retry or fail only from the newest claim (ground   *)
(*      truth is the ghost claim epoch, not the SQL token); (b) the token  *)
(*      never decreases and every claim strictly increases it.             *)
(*  NoLostReopen: a reopen (replay schedule or recovery replay) leaves the *)
(*      row owing a run that starts after the request. Safety: an owing   *)
(*      row is never succeeded. Liveness: the debt is eventually paid by a *)
(*      claim that begins after the request, or by a dead letter. A dead   *)
(*      letter discharges it because migration 093/365 clears the flag on  *)
(*      dead_letter by design and only an operator replay reopens it.     *)
(*  (no-orphan-activation is a projector property; see ProjectorGeneration)*)
(*                                                                         *)
(* Abstracted away: claimed vs running (every statement treats them        *)
(* alike); domains, readiness gates, batch claims, the lease mirror table  *)
(* (phase 1 keeps the main row authoritative); generation staleness and    *)
(* the supersede sweep; attempt_count budgets. All rows share ONE conflict *)
(* key, the worst case for the conflict fence. lease_owner is the constant *)
(* "reducer" for every worker (cmd/reducer), so the token is the fence.    *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS Rows, Workers, MaxStalls, MaxCrashes, MaxReplays, MaxRecoveries,
          MaxRetries, MaxFails

None == "none"
Statuses == {"pending", "retrying", "claimed", "succeeded", "dead_letter"}

VARIABLES
    status,   \* fact_work_items.status per row
    tok,      \* last_attempt_at, the fence token
    appExp,   \* lease lapsed on the claimer's app clock ($1)
    dbExp,    \* lease lapsed on the database clock (clock_timestamp())
    flag,     \* cross_scope_replay_required
    phase,    \* worker phase: "idle", "snap" (snapshot taken), "held"
    target,   \* row a worker snapshotted or holds
    wTok,     \* token the worker's claim returned
    wEpoch,   \* ghost: claim epoch the worker holds
    rowEpoch, \* ghost: epoch of the row's newest claim
    epoch,    \* ghost: claims so far
    owed,     \* ghost: a reopen is waiting for a run that starts after it
    stale,    \* ghost: the queue accepted a write from a superseded claim
    budget    \* environment budgets

vars == <<status, tok, appExp, dbExp, flag, phase, target, wTok, wEpoch,
          rowEpoch, epoch, owed, stale, budget>>

Init ==
    /\ status = [r \in Rows |-> "pending"]
    /\ tok = [r \in Rows |-> 0]
    /\ appExp = [r \in Rows |-> FALSE]
    /\ dbExp = [r \in Rows |-> FALSE]
    /\ flag = [r \in Rows |-> FALSE]
    /\ phase = [w \in Workers |-> "idle"]
    /\ target = [w \in Workers |-> None]
    /\ wTok = [w \in Workers |-> 0]
    /\ wEpoch = [w \in Workers |-> 0]
    /\ rowEpoch = [r \in Rows |-> 0]
    /\ epoch = 0
    /\ owed = [r \in Rows |-> FALSE]
    /\ stale = FALSE
    /\ budget = [stall |-> MaxStalls, crash |-> MaxCrashes,
                 replay |-> MaxReplays, recovery |-> MaxRecoveries,
                 retry |-> MaxRetries, fail |-> MaxFails]

\* The candidate CTE's row-self predicates: claimable status and, for a
\* claimed row, a lease already lapsed on the claimer's app clock.
RowClaimable(r) ==
    \/ status[r] \in {"pending", "retrying"}
    \/ status[r] = "claimed" /\ appExp[r]

\* The conflict-key NOT EXISTS guard: no OTHER claimed/running row on the key.
KeyFree(r) == \A o \in Rows \ {r} : status[o] # "claimed"

\* fact_work_items_reducer_live_lease_uniq, enforced at commit.
UniqueLeaseIndexAllows(r) == KeyFree(r)

\* The next fence token. The CASE always yields a later timestamp.
NextTok(r) == tok[r] + 1

\* The fence every holder-side statement carries:
\* lease_owner = 'reducer' AND status IN ('claimed','running')
\* AND claim_until > clock_timestamp() AND last_attempt_at = $token.
FenceAccepts(w, r) ==
    /\ status[r] = "claimed"
    /\ ~dbExp[r]
    /\ tok[r] = wTok[w]

ClaimSnapshot(w) ==
    /\ phase[w] = "idle"
    /\ \E r \in Rows :
        /\ RowClaimable(r)
        /\ KeyFree(r)
        /\ phase' = [phase EXCEPT ![w] = "snap"]
        /\ target' = [target EXCEPT ![w] = r]
    /\ UNCHANGED <<status, tok, appExp, dbExp, flag, wTok, wEpoch, rowEpoch,
                   epoch, owed, stale, budget>>

ClaimCommit(w) ==
    /\ phase[w] = "snap"
    /\ LET r == target[w] IN
        IF RowClaimable(r) /\ UniqueLeaseIndexAllows(r)
        THEN /\ status' = [status EXCEPT ![r] = "claimed"]
             /\ tok' = [tok EXCEPT ![r] = NextTok(r)]
             /\ appExp' = [appExp EXCEPT ![r] = FALSE]
             /\ dbExp' = [dbExp EXCEPT ![r] = FALSE]
             /\ phase' = [phase EXCEPT ![w] = "held"]
             /\ wTok' = [wTok EXCEPT ![w] = NextTok(r)]
             /\ epoch' = epoch + 1
             /\ wEpoch' = [wEpoch EXCEPT ![w] = epoch + 1]
             /\ rowEpoch' = [rowEpoch EXCEPT ![r] = epoch + 1]
             /\ owed' = [owed EXCEPT ![r] = FALSE]
             /\ UNCHANGED <<flag, target, stale, budget>>
        \* SKIP LOCKED / EvalPlanQual dropped the row, or 23505 aborted.
        ELSE /\ phase' = [phase EXCEPT ![w] = "idle"]
             /\ target' = [target EXCEPT ![w] = None]
             /\ UNCHANGED <<status, tok, appExp, dbExp, flag, wTok, wEpoch,
                            rowEpoch, epoch, owed, stale, budget>>

\* A holder-side statement: Apply when the fence accepts, otherwise the
\* worker sees zero rows matched and abandons the claim.
Release(w) ==
    /\ phase' = [phase EXCEPT ![w] = "idle"]
    /\ target' = [target EXCEPT ![w] = None]

Heartbeat(w) ==
    /\ phase[w] = "held"
    /\ LET r == target[w] IN
        IF FenceAccepts(w, r)
        THEN /\ appExp' = [appExp EXCEPT ![r] = FALSE]
             /\ dbExp' = [dbExp EXCEPT ![r] = FALSE]
             /\ stale' = (stale \/ wEpoch[w] # rowEpoch[r])
             /\ UNCHANGED <<status, tok, flag, phase, target, wTok, wEpoch,
                            rowEpoch, epoch, owed, budget>>
        ELSE /\ Release(w)
             /\ UNCHANGED <<status, tok, appExp, dbExp, flag, wTok, wEpoch,
                            rowEpoch, epoch, owed, stale, budget>>

Ack(w) ==
    /\ phase[w] = "held"
    /\ LET r == target[w] IN
        /\ IF FenceAccepts(w, r)
           THEN \* BEFORE UPDATE trigger: a flagged ACK reruns once.
                /\ status' = [status EXCEPT ![r] =
                                IF flag[r] THEN "pending" ELSE "succeeded"]
                /\ flag' = [flag EXCEPT ![r] = FALSE]
                /\ stale' = (stale \/ wEpoch[w] # rowEpoch[r])
           ELSE UNCHANGED <<status, flag, stale>>
        /\ Release(w)
    /\ UNCHANGED <<tok, appExp, dbExp, wTok, wEpoch, rowEpoch, epoch, owed,
                   budget>>

Retry(w) ==
    /\ phase[w] = "held"
    /\ budget.retry > 0
    /\ LET r == target[w] IN
        /\ IF FenceAccepts(w, r)
           THEN /\ status' = [status EXCEPT ![r] = "retrying"]
                /\ flag' = [flag EXCEPT ![r] = FALSE]
                /\ stale' = (stale \/ wEpoch[w] # rowEpoch[r])
           ELSE UNCHANGED <<status, flag, stale>>
        /\ Release(w)
    /\ budget' = [budget EXCEPT !.retry = @ - 1]
    /\ UNCHANGED <<tok, appExp, dbExp, wTok, wEpoch, rowEpoch, epoch, owed>>

Fail(w) ==
    /\ phase[w] = "held"
    /\ budget.fail > 0
    /\ LET r == target[w] IN
        /\ IF FenceAccepts(w, r)
           THEN /\ status' = [status EXCEPT ![r] = "dead_letter"]
                /\ flag' = [flag EXCEPT ![r] = FALSE]
                /\ owed' = [owed EXCEPT ![r] = FALSE]
                /\ stale' = (stale \/ wEpoch[w] # rowEpoch[r])
           ELSE UNCHANGED <<status, flag, owed, stale>>
        /\ Release(w)
    /\ budget' = [budget EXCEPT !.fail = @ - 1]
    /\ UNCHANGED <<tok, appExp, dbExp, wTok, wEpoch, rowEpoch, epoch>>

\* A worker dies or stalls forever without a word to the queue.
Crash(w) ==
    /\ phase[w] = "held"
    /\ budget.crash > 0
    /\ Release(w)
    /\ budget' = [budget EXCEPT !.crash = @ - 1]
    /\ UNCHANGED <<status, tok, appExp, dbExp, flag, wTok, wEpoch, rowEpoch,
                   epoch, owed, stale>>

\* Some live worker still holds the row's newest claim.
HolderAlive(r) ==
    \E w \in Workers : phase[w] = "held" /\ target[w] = r
                       /\ wEpoch[w] = rowEpoch[r]

\* A lease whose holder is gone lapses on both clocks (fair).
AbandonedExpire(r) ==
    /\ status[r] = "claimed"
    /\ ~HolderAlive(r)
    /\ ~(appExp[r] /\ dbExp[r])
    /\ appExp' = [appExp EXCEPT ![r] = TRUE]
    /\ dbExp' = [dbExp EXCEPT ![r] = TRUE]
    /\ UNCHANGED <<status, tok, flag, phase, target, wTok, wEpoch, rowEpoch,
                   epoch, owed, stale, budget>>

\* A live holder's lease lapses on one clock (a stall or clock skew).
StallAppClock(r) ==
    /\ status[r] = "claimed" /\ ~appExp[r] /\ budget.stall > 0
    /\ appExp' = [appExp EXCEPT ![r] = TRUE]
    /\ budget' = [budget EXCEPT !.stall = @ - 1]
    /\ UNCHANGED <<status, tok, dbExp, flag, phase, target, wTok, wEpoch,
                   rowEpoch, epoch, owed, stale>>

StallDbClock(r) ==
    /\ status[r] = "claimed" /\ ~dbExp[r] /\ budget.stall > 0
    /\ dbExp' = [dbExp EXCEPT ![r] = TRUE]
    /\ budget' = [budget EXCEPT !.stall = @ - 1]
    /\ UNCHANGED <<status, tok, appExp, flag, phase, target, wTok, wEpoch,
                   rowEpoch, epoch, owed, stale>>

ScheduleReplay(r) ==
    /\ budget.replay > 0
    /\ status[r] \in {"pending", "retrying", "claimed", "succeeded"}
    /\ status' = [status EXCEPT ![r] =
                    IF @ = "succeeded" THEN "pending" ELSE @]
    /\ flag' = [flag EXCEPT ![r] = (@ \/ status[r] = "claimed")]
    /\ owed' = [owed EXCEPT ![r] = TRUE]
    /\ budget' = [budget EXCEPT !.replay = @ - 1]
    /\ UNCHANGED <<tok, appExp, dbExp, phase, target, wTok, wEpoch, rowEpoch,
                   epoch, stale>>

RecoveryReplay(r) ==
    /\ budget.recovery > 0
    /\ status[r] = "dead_letter"
    /\ status' = [status EXCEPT ![r] = "pending"]
    /\ owed' = [owed EXCEPT ![r] = TRUE]
    /\ budget' = [budget EXCEPT !.recovery = @ - 1]
    /\ UNCHANGED <<tok, appExp, dbExp, flag, phase, target, wTok, wEpoch,
                   rowEpoch, epoch, stale>>

Next ==
    \/ \E w \in Workers :
        \/ ClaimSnapshot(w) \/ ClaimCommit(w) \/ Heartbeat(w) \/ Ack(w)
        \/ Retry(w) \/ Fail(w) \/ Crash(w)
    \/ \E r \in Rows :
        \/ AbandonedExpire(r) \/ StallAppClock(r) \/ StallDbClock(r)
        \/ ScheduleReplay(r) \/ RecoveryReplay(r)

\* Fairness: idle workers keep claiming, holders eventually finish (Ack is
\* always enabled while held, so heartbeats cannot postpone it forever), and
\* an abandoned lease eventually lapses. Crashes, stalls and reopens are
\* environment choices and get no fairness.
Fairness ==
    /\ \A w \in Workers :
        /\ WF_vars(ClaimSnapshot(w))
        /\ WF_vars(ClaimCommit(w))
        /\ WF_vars(Ack(w))
    /\ \A r \in Rows : WF_vars(AbandonedExpire(r))

Spec == Init /\ [][Next]_vars /\ Fairness

-----------------------------------------------------------------------------
TypeOK ==
    /\ status \in [Rows -> Statuses]
    /\ tok \in [Rows -> Nat]
    /\ phase \in [Workers -> {"idle", "snap", "held"}]
    /\ target \in [Workers -> Rows \cup {None}]
    /\ flag \in [Rows -> BOOLEAN]
    /\ owed \in [Rows -> BOOLEAN]

\* Workers holding a claim the row's fence would accept right now.
AcceptedHolders(r) ==
    {w \in Workers : phase[w] = "held" /\ target[w] = r /\ FenceAccepts(w, r)}

NoDoubleClaim ==
    /\ \A r \in Rows : Cardinality(AcceptedHolders(r)) <= 1
    /\ Cardinality({r \in Rows : status[r] = "claimed"}) <= 1

StaleWriteNeverAccepted == ~stale

TokenMonotonic ==
    [][\A r \in Rows :
        /\ tok'[r] >= tok[r]
        /\ (rowEpoch'[r] # rowEpoch[r]) => tok'[r] > tok[r]]_vars

NoLostReopenSafety == \A r \in Rows : owed[r] => status[r] # "succeeded"

NoLostReopenLiveness == \A r \in Rows : owed[r] ~> ~owed[r]
=============================================================================
