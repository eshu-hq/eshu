-------------------------- MODULE TraceReducerLease --------------------------
(***************************************************************************)
(* Trace validation over ReducerLease (#12387): a recorded execution of    *)
(* the live Postgres reducer queue, as NDJSON emitted by the live tests   *)
(* in go/internal/storage/postgres/tla_trace_*_test.go under               *)
(* ESHU_TLA_TRACE_OUT, must be a behavior of the committed ReducerLease    *)
(* next-state relation.                                                    *)
(*                                                                         *)
(* TraceLog is a sequence of records, one per observed SQL statement:      *)
(*   [action |-> "claim"|"heartbeat"|"ack"|"retry"|"fail"|"expire"|       *)
(*              "reopen",                                                  *)
(*    worker |-> the model worker holding the claim ("none" for the        *)
(*              environment steps expire/reopen),                          *)
(*    row    |-> the model row, status |-> observed post-statement status, *)
(*    tok    |-> observed fence-token ordinal (distinct last_attempt_at    *)
(*              values of the row, numbered in first-seen order; a claim   *)
(*              that fails to advance last_attempt_at reuses an ordinal    *)
(*              and is rejected here),                                     *)
(*    accepted |-> whether the SQL fence accepted the write]               *)
(*                                                                         *)
(* Every trace step either runs the named base action (ClaimSnapshot and   *)
(* ClaimCommit are the two halves of one observed claim statement) and     *)
(* checks the observed post-state and fence verdict against the model, or  *)
(* no step is enabled and TLC reports deadlock at the offending record:    *)
(* tpos in the deadlock state is its 1-based index. A step that runs but   *)
(* breaks a base invariant (a stale write the ghost epoch catches) is      *)
(* reported by that invariant's name. CHECK_DEADLOCK stays TRUE for trace  *)
(* models; the tflip sink past the end of the trace keeps a fully consumed *)
(* trace from looking deadlocked.                                          *)
(*                                                                         *)
(* Abstracted away, beyond ReducerLease's own list: a trace is one         *)
(* sequential execution, so this validates statement-level guards and      *)
(* effects, not interleavings inside a statement (model checking the      *)
(* base spec covers those). Only the target row's post-state is recorded.  *)
(* Trace cfgs check the base safety invariants plus TokenMonotonic, but    *)
(* no liveness property: a recorded trace may legitimately end mid-flight. *)
(***************************************************************************)
EXTENDS ReducerLease, Sequences

\* The committed example execution. scripts/verify-formal-specs.sh
\* --trace-validate runs TLC on a temp copy of this module with this
\* single-line definition replaced by the recorded trace (a TLC cfg
\* cannot carry a sequence-of-records constant).
TraceLog == <<[action |-> "claim", worker |-> "w1", row |-> "r1", status |-> "claimed", tok |-> 1, accepted |-> TRUE], [action |-> "heartbeat", worker |-> "w1", row |-> "r1", status |-> "claimed", tok |-> 1, accepted |-> TRUE], [action |-> "expire", worker |-> "none", row |-> "r1", status |-> "claimed", tok |-> 1, accepted |-> TRUE], [action |-> "claim", worker |-> "w2", row |-> "r1", status |-> "claimed", tok |-> 2, accepted |-> TRUE], [action |-> "heartbeat", worker |-> "w1", row |-> "r1", status |-> "claimed", tok |-> 2, accepted |-> FALSE], [action |-> "ack", worker |-> "w2", row |-> "r1", status |-> "succeeded", tok |-> 2, accepted |-> TRUE], [action |-> "reopen", worker |-> "none", row |-> "r1", status |-> "pending", tok |-> 2, accepted |-> TRUE], [action |-> "claim", worker |-> "w1", row |-> "r1", status |-> "claimed", tok |-> 3, accepted |-> TRUE], [action |-> "ack", worker |-> "w1", row |-> "r1", status |-> "succeeded", tok |-> 3, accepted |-> TRUE], [action |-> "claim", worker |-> "w1", row |-> "r2", status |-> "claimed", tok |-> 1, accepted |-> TRUE], [action |-> "retry", worker |-> "w1", row |-> "r2", status |-> "retrying", tok |-> 1, accepted |-> TRUE]>>

VARIABLES tpos, tsub, tflip

tvars == <<status, tok, appExp, dbExp, flag, phase, target, wTok, wEpoch,
            rowEpoch, epoch, owed, stale, budget, tpos, tsub, tflip>>

TraceDone == tpos > Len(TraceLog)

Rec == IF TraceDone
       THEN [action |-> "done", worker |-> "none", row |-> "none",
             status |-> "none", tok |-> 0, accepted |-> FALSE]
       ELSE TraceLog[tpos]

TraceInit == Init /\ tpos = 1 /\ tsub = FALSE /\ tflip = FALSE

\* One observed claim statement: the base model's snapshot, then its commit.
TClaimSnapshot ==
    /\ Rec.action = "claim" /\ ~tsub
    /\ \E w \in Workers :
        /\ Rec.worker = w
        /\ ClaimSnapshot(w)
        /\ target'[w] = Rec.row
    /\ tsub' = TRUE
    /\ UNCHANGED <<tpos, tflip>>

TClaimCommit ==
    /\ Rec.action = "claim" /\ tsub /\ Rec.accepted
    /\ \E w \in Workers :
        /\ Rec.worker = w
        /\ ClaimCommit(w)
        /\ phase'[w] = "held"
        /\ status'[Rec.row] = Rec.status
        /\ tok'[Rec.row] = Rec.tok
    /\ tsub' = FALSE
    /\ tpos' = tpos + 1
    /\ UNCHANGED tflip

\* A holder-side statement. The observed fence verdict must equal the
\* model's: a write the SQL accepted from a superseded claim, or refused
\* from the current holder, has no enabled step.
THolder ==
    /\ Rec.action \in {"heartbeat", "ack", "retry", "fail"} /\ ~tsub
    /\ \E w \in Workers :
        /\ Rec.worker = w
        /\ target[w] = Rec.row
        /\ Rec.accepted = FenceAccepts(w, Rec.row)
        /\ \/ Rec.action = "heartbeat" /\ Heartbeat(w)
           \/ Rec.action = "ack" /\ Ack(w)
           \/ Rec.action = "retry" /\ Retry(w)
           \/ Rec.action = "fail" /\ Fail(w)
        /\ status'[Rec.row] = Rec.status
        /\ tok'[Rec.row] = Rec.tok
    /\ tpos' = tpos + 1
    /\ UNCHANGED <<tsub, tflip>>

\* Lease lapse on the two clocks: one or two base clock steps per record.
\* Environment steps carry no holder: worker is "none" and the lapse is
\* not a fenced write, so accepted is TRUE.
TExpire ==
    /\ Rec.action = "expire" /\ Rec.worker = "none" /\ Rec.accepted
    /\ LET r == Rec.row IN
        /\ \/ AbandonedExpire(r) \/ StallAppClock(r) \/ StallDbClock(r)
        /\ IF appExp'[r] /\ dbExp'[r]
           THEN /\ status'[r] = Rec.status
                /\ tok'[r] = Rec.tok
                /\ tpos' = tpos + 1
                /\ tsub' = FALSE
           ELSE /\ tpos' = tpos
                /\ tsub' = TRUE
    /\ UNCHANGED tflip

TReopen ==
    /\ Rec.action = "reopen" /\ Rec.worker = "none" /\ Rec.accepted /\ ~tsub
    /\ LET r == Rec.row IN
        /\ ScheduleReplay(r) \/ RecoveryReplay(r)
        /\ status'[r] = Rec.status
        /\ tok'[r] = Rec.tok
    /\ tpos' = tpos + 1
    /\ UNCHANGED <<tsub, tflip>>

TraceStep == TClaimSnapshot \/ TClaimCommit \/ THolder \/ TExpire \/ TReopen

TraceNext ==
    IF TraceDone
    THEN /\ tflip' = ~tflip
         /\ UNCHANGED <<status, tok, appExp, dbExp, flag, phase, target,
                        wTok, wEpoch, rowEpoch, epoch, owed, stale, budget,
                        tpos, tsub>>
    ELSE TraceStep

TraceSpec == TraceInit /\ [][TraceNext]_tvars

TraceTypeOK ==
    /\ tpos \in 1..(Len(TraceLog) + 1)
    /\ tsub \in BOOLEAN
    /\ tflip \in BOOLEAN
=============================================================================
