--------------------------- MODULE ReducerFailBatch ---------------------------
(***************************************************************************)
(* Reducer FailBatch wide blocking-set parking under the Postgres btree    *)
(* index-row limit (#12040, #11297, #11350, contract row batch:fail-batch).*)
(* Models ReducerQueue.FailBatch (reducer_queue_batch.go), failIntent      *)
(* (reducer_queue_helpers.go), failReducerWorkQuery / retryReducerWorkQuery*)
(* (reducer_queue.go), and narrowed waiting key bounding                   *)
(* (reducer_waiting_narrow.go, reducer_waiting_narrow_bound.go):           *)
(*                                                                         *)
(*  FailBatchStep  iterates claimed intents in the batch sequentially and  *)
(*      calls failIntent per item:                                         *)
(*      - counting_exhausted: executes failReducerWorkQuery -> dead_letter *)
(*        (fenced by status, claim_until > clock_timestamp(), token).      *)
(*      - readiness_wait (narrow_fit, narrow_wide, unrepresentable):       *)
(*        1) executes retryReducerWorkQuery (fenced) -> retrying on the    *)
(*           ~10m backstop;                                                *)
(*        2) runs narrowedWaitingKey / boundWaitingScopeIDs under          *)
(*           BtreeSafeBudget (2000 bytes, safely below PostgresBtreeMax    *)
(*           2704):                                                        *)
(*             * narrow_fit: fits whole (300B <= 2000B) -> parks wait row. *)
(*             * narrow_wide: raw 4000B > 2704B, cut to sorted prefix      *)
(*               (1800B <= 2000B, kept > 0) -> parks wait row cleanly.     *)
(*             * unrepresentable: even 1 blocker > 2000B -> parks NOTHING, *)
(*               no coarse fallback (which would spin), no oversized SQL   *)
(*               INSERT, leaves row retrying on the 10m backstop.          *)
(*        3) classifyWaitingInsertError catches SQLSTATE 54000 on any edge *)
(*           insert without aborting FailBatch (Handle54000OnInsert).      *)
(*  Stall / ReclaimByOther  models lease expiry and concurrent claim theft *)
(*      prevention when FailBatch is slow across batch items.              *)
(*  BlockerWake / BackstopExpire / ReclaimAndAck  proves retrying and      *)
(*      unrepresentable items are never stranded.                          *)
(*                                                                         *)
(* Properties:                                                             *)
(*  NoFatal54000: FailBatch never aborts with SQLSTATE 54000.              *)
(*  ParkedWaitUnderBtreeLimit: every parked wait row fits <= 2000B and     *)
(*      <= 2704B with a non-empty blocking prefix.                         *)
(*  WideWaitParksCut: a representable wide failure parks a bounded wait    *)
(*      row rather than silently dropping the wait.                        *)
(*  UnrepresentableClean: an unrepresentable blocking set parks 0 rows,    *)
(*      never falls back to a spinning coarse key, and never sends an      *)
(*      oversized row to Postgres INSERT (indexRowRejected = 0).           *)
(*  StaleWriteNeverAccepted: a FailBatch step whose claim expired and was  *)
(*      reclaimed is refused by the row fence without touching the row.    *)
(*  NoStrandedItem: every retrying item eventually wakes and completes.    *)
(*                                                                         *)
(* Abstracted away: 64-item scale (3 items represent fit, wide, and        *)
(* unrepresentable classes), JSONB serialization byte overhead, and full   *)
(* multi-row ClaimBatch selection (modeled in ReducerBatch).               *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets, Sequences

CONSTANTS MaxStalls

None == "none"
Items == {"i1", "i2", "i3"}
BatchSeq == <<"i1", "i2", "i3">>

BtreeSafeBudget == 2000
PostgresBtreeMax == 2704

Statuses == {"claimed", "retrying", "pending", "succeeded", "dead_letter"}
WaitStates == {"none", "parked", "unrep_skipped", "coarse_spin"}
Causes == {"narrow_fit", "narrow_wide", "unrepresentable", "counting_exhausted"}

VARIABLES
    cause,            \* failure cause per batch item
    status,           \* fact_work_items.status per item
    tok,              \* last_attempt_at fence token per item
    wTok,             \* token held by FailBatch worker w1
    dbExp,            \* claim_until <= clock_timestamp()
    rowEpoch,         \* ghost: current claim epoch on row (w1 holds 1)
    stale,            \* ghost: FailBatch accepted a write on a stolen claim
    batchIdx,         \* next index in BatchSeq (1..4)
    batchRejected,    \* TRUE if FailBatch stopped on ErrReducerClaimRejected
    batchFatal54000,  \* TRUE if FailBatch aborted on SQLSTATE 54000
    waitState,        \* reducer_waiting_items state per item
    parkedBytes,      \* index row bytes written to reducer_waiting_items
    parkedKeep,       \* number of blocking scope ids kept in parked wait row
    indexRowRejected, \* count of SQLSTATE 54000 rejections caught
    spinRisk,         \* TRUE if unrepresentable fell back to coarse spin key
    stallBudget       \* bound on concurrent lease stalls during FailBatch

vars == <<cause, status, tok, wTok, dbExp, rowEpoch, stale, batchIdx,
          batchRejected, batchFatal54000, waitState, parkedBytes, parkedKeep,
          indexRowRejected, spinRisk, stallBudget>>

Init ==
    /\ cause \in [Items -> Causes]
    /\ cause["i1"] \in {"narrow_fit", "counting_exhausted"}
    /\ cause["i2"] = "narrow_wide"
    /\ cause["i3"] = "unrepresentable"
    /\ status = [i \in Items |-> "claimed"]
    /\ tok = [i \in Items |-> 1]
    /\ wTok = [i \in Items |-> 1]
    /\ dbExp = [i \in Items |-> FALSE]
    /\ rowEpoch = [i \in Items |-> 1]
    /\ stale = FALSE
    /\ batchIdx = 1
    /\ batchRejected = FALSE
    /\ batchFatal54000 = FALSE
    /\ waitState = [i \in Items |-> "none"]
    /\ parkedBytes = [i \in Items |-> 0]
    /\ parkedKeep = [i \in Items |-> 0]
    /\ indexRowRejected = 0
    /\ spinRisk = FALSE
    /\ stallBudget = MaxStalls

\* narrowedWaitingKey + boundWaitingScopeIDs (#11297).
BoundNarrowedKey(c) ==
    CASE c = "narrow_fit"      -> [act |-> "park",  bytes |-> 300,  kept |-> 2]
      [] c = "narrow_wide"     -> [act |-> "park",  bytes |-> 1800, kept |-> 3]
      [] c = "unrepresentable" -> [act |-> "unrep", bytes |-> 0,    kept |-> 0]
      [] OTHER                 -> [act |-> "none",  bytes |-> 0,    kept |-> 0]

\* classifyWaitingInsertError catches SQLSTATE 54000 in failIntent (#11297).
Handle54000OnInsert == TRUE

\* retryReducerWorkQuery / failReducerWorkQuery holder fence.
FenceAccepts(i) ==
    status[i] = "claimed" /\ ~dbExp[i] /\ tok[i] = wTok[i]

FailBatchStep ==
    /\ ~batchRejected
    /\ ~batchFatal54000
    /\ batchIdx <= Len(BatchSeq)
    /\ LET i == BatchSeq[batchIdx]
           c == cause[i]
       IN
        IF ~FenceAccepts(i)
        THEN /\ batchRejected' = TRUE
             /\ UNCHANGED <<cause, status, tok, wTok, dbExp, rowEpoch, stale,
                            batchIdx, batchFatal54000, waitState, parkedBytes,
                            parkedKeep, indexRowRejected, spinRisk, stallBudget>>
        ELSE /\ stale' = (stale \/ rowEpoch[i] # 1)
             /\ IF c = "counting_exhausted"
                THEN /\ status' = [status EXCEPT ![i] = "dead_letter"]
                     /\ batchIdx' = batchIdx + 1
                     /\ UNCHANGED <<batchFatal54000, waitState, parkedBytes,
                                    parkedKeep, indexRowRejected, spinRisk>>
                ELSE LET k == BoundNarrowedKey(c) IN
                     /\ status' = [status EXCEPT ![i] = "retrying"]
                     /\ IF k.act = "unrep"
                        THEN /\ waitState' = [waitState EXCEPT ![i] = "unrep_skipped"]
                             /\ batchIdx' = batchIdx + 1
                             /\ UNCHANGED <<batchFatal54000, parkedBytes,
                                            parkedKeep, indexRowRejected, spinRisk>>
                        ELSE IF k.act = "coarse"
                        THEN /\ waitState' = [waitState EXCEPT ![i] = "coarse_spin"]
                             /\ spinRisk' = TRUE
                             /\ batchIdx' = batchIdx + 1
                             /\ UNCHANGED <<batchFatal54000, parkedBytes,
                                            parkedKeep, indexRowRejected>>
                        ELSE IF k.bytes > PostgresBtreeMax
                        THEN /\ indexRowRejected' = indexRowRejected + 1
                             /\ IF Handle54000OnInsert
                                THEN /\ waitState' = [waitState EXCEPT ![i] = "none"]
                                     /\ batchIdx' = batchIdx + 1
                                     /\ UNCHANGED <<batchFatal54000, parkedBytes,
                                                    parkedKeep, spinRisk>>
                                ELSE /\ batchFatal54000' = TRUE
                                     /\ UNCHANGED <<batchIdx, waitState, parkedBytes,
                                                    parkedKeep, spinRisk>>
                        ELSE /\ waitState' = [waitState EXCEPT ![i] = "parked"]
                             /\ parkedBytes' = [parkedBytes EXCEPT ![i] = k.bytes]
                             /\ parkedKeep' = [parkedKeep EXCEPT ![i] = k.kept]
                             /\ batchIdx' = batchIdx + 1
                             /\ UNCHANGED <<batchFatal54000, indexRowRejected,
                                            spinRisk>>
             /\ UNCHANGED <<cause, tok, wTok, dbExp, rowEpoch, batchRejected,
                            stallBudget>>

Stall(i) ==
    /\ status[i] = "claimed" /\ ~dbExp[i] /\ rowEpoch[i] = 1 /\ stallBudget > 0
    /\ dbExp' = [dbExp EXCEPT ![i] = TRUE]
    /\ stallBudget' = stallBudget - 1
    /\ UNCHANGED <<cause, status, tok, wTok, rowEpoch, stale, batchIdx,
                   batchRejected, batchFatal54000, waitState, parkedBytes,
                   parkedKeep, indexRowRejected, spinRisk>>

ReclaimByOther(i) ==
    /\ status[i] = "claimed" /\ dbExp[i] /\ rowEpoch[i] = 1
    /\ tok' = [tok EXCEPT ![i] = @ + 1]
    /\ dbExp' = [dbExp EXCEPT ![i] = FALSE]
    /\ rowEpoch' = [rowEpoch EXCEPT ![i] = @ + 1]
    /\ UNCHANGED <<cause, status, wTok, stale, batchIdx, batchRejected,
                   batchFatal54000, waitState, parkedBytes, parkedKeep,
                   indexRowRejected, spinRisk, stallBudget>>

BlockerWake(i) ==
    /\ status[i] = "retrying" /\ waitState[i] = "parked"
    /\ status' = [status EXCEPT ![i] = "pending"]
    /\ waitState' = [waitState EXCEPT ![i] = "none"]
    /\ UNCHANGED <<cause, tok, wTok, dbExp, rowEpoch, stale, batchIdx,
                   batchRejected, batchFatal54000, parkedBytes, parkedKeep,
                   indexRowRejected, spinRisk, stallBudget>>

BackstopExpire(i) ==
    /\ status[i] = "retrying"
    /\ status' = [status EXCEPT ![i] = "pending"]
    /\ waitState' = [waitState EXCEPT ![i] = "none"]
    /\ UNCHANGED <<cause, tok, wTok, dbExp, rowEpoch, stale, batchIdx,
                   batchRejected, batchFatal54000, parkedBytes, parkedKeep,
                   indexRowRejected, spinRisk, stallBudget>>

ReclaimAndAck(i) ==
    /\ status[i] = "pending" \/ (status[i] = "claimed" /\ rowEpoch[i] > 1)
    /\ status' = [status EXCEPT ![i] = "succeeded"]
    /\ UNCHANGED <<cause, tok, wTok, dbExp, rowEpoch, stale, batchIdx,
                   batchRejected, batchFatal54000, waitState, parkedBytes,
                   parkedKeep, indexRowRejected, spinRisk, stallBudget>>

Next ==
    \/ FailBatchStep
    \/ \E i \in Items :
        \/ Stall(i) \/ ReclaimByOther(i) \/ BlockerWake(i)
        \/ BackstopExpire(i) \/ ReclaimAndAck(i)

Fairness ==
    /\ WF_vars(FailBatchStep)
    /\ \A i \in Items : WF_vars(BackstopExpire(i)) /\ WF_vars(ReclaimAndAck(i))

Spec == Init /\ [][Next]_vars /\ Fairness

-----------------------------------------------------------------------------
TypeOK ==
    /\ cause \in [Items -> Causes]
    /\ status \in [Items -> Statuses]
    /\ waitState \in [Items -> WaitStates]
    /\ batchIdx \in 1..(Len(BatchSeq) + 1)
    /\ batchRejected \in BOOLEAN
    /\ batchFatal54000 \in BOOLEAN
    /\ spinRisk \in BOOLEAN

NoFatal54000 == ~batchFatal54000

ParkedWaitUnderBtreeLimit ==
    \A i \in Items :
        waitState[i] = "parked" =>
            /\ parkedBytes[i] <= BtreeSafeBudget
            /\ parkedBytes[i] <= PostgresBtreeMax
            /\ parkedKeep[i] > 0

WideWaitParksCut ==
    \A i \in Items :
        (cause[i] = "narrow_wide" /\ status[i] = "retrying") =>
            waitState[i] = "parked"

UnrepresentableClean ==
    /\ ~spinRisk
    /\ indexRowRejected = 0
    /\ \A i \in Items :
        cause[i] = "unrepresentable" => waitState[i] # "parked"

StaleWriteNeverAccepted == ~stale

NoStrandedItem ==
    \A i \in Items : status[i] = "retrying" ~> status[i] \in {"pending", "succeeded"}
=============================================================================
