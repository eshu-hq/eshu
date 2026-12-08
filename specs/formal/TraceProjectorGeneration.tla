----------------------- MODULE TraceProjectorGeneration -----------------------
(***************************************************************************)
(* Trace validation over ProjectorGeneration (#12387): a recorded         *)
(* execution of the live Postgres projector queue, as NDJSON emitted by    *)
(* the live tests in go/internal/storage/postgres/tla_trace_*_test.go      *)
(* under ESHU_TLA_TRACE_OUT, must be a behavior of the committed           *)
(* ProjectorGeneration next-state relation. The trace discipline (enabled  *)
(* step or deadlock at tpos, base invariants by name, CHECK_DEADLOCK TRUE, *)
(* safety invariants plus ScopeFenceMonotonic and SupersededIsTerminal,    *)
(* no liveness) is TraceReducerLease's; see its header.                    *)
(*                                                                         *)
(* TraceLog records, one per observed SQL statement:                       *)
(*   [action |-> "ingest"|"claim"|"heartbeat"|"ack"|"retry"|"fail"|        *)
(*              "expire"|"reproject"|"recovery_replay"|"retention"|       *)
(*              "supersede",                                               *)
(*    worker |-> the model worker holding the claim ("none" for the        *)
(*              environment steps), gen |-> "g1"|"g2" by generation order, *)
(*    status |-> observed post-statement work-row status,                  *)
(*    gstatus |-> observed post-statement scope_generations status,        *)
(*    attempt |-> observed attempt_count, fence |-> observed scope claim   *)
(*              fence, accepted |-> whether the SQL fence accepted]        *)
(*                                                                         *)
(* "supersede" names an observed heartbeat or Ack whose row ended          *)
(* superseded (the heartbeat stale-generation branch, or the Ack #7130     *)
(* activation refusal); the step runs the base Heartbeat or Ack, whichever *)
(* the state admits, and pins the superseded post-state. The claim sweep   *)
(* and Ack obsolete supersede of OTHER generations are not separate        *)
(* records: only the target generation's post-state is recorded, and the   *)
(* base actions still perform their sweep effects on the sibling.          *)
(***************************************************************************)
EXTENDS ProjectorGeneration, Sequences

\* The committed example execution; --trace-validate replaces this
\* single-line definition in a temp copy (see TraceReducerLease).
TraceLog == <<[action |-> "claim", worker |-> "w1", gen |-> "g1", status |-> "claimed", gstatus |-> "pending", attempt |-> 1, fence |-> 1, accepted |-> TRUE], [action |-> "heartbeat", worker |-> "w1", gen |-> "g1", status |-> "claimed", gstatus |-> "pending", attempt |-> 1, fence |-> 1, accepted |-> TRUE], [action |-> "ack", worker |-> "w1", gen |-> "g1", status |-> "succeeded", gstatus |-> "active", attempt |-> 1, fence |-> 1, accepted |-> TRUE], [action |-> "reproject", worker |-> "none", gen |-> "g1", status |-> "pending", gstatus |-> "active", attempt |-> 1, fence |-> 1, accepted |-> TRUE], [action |-> "claim", worker |-> "w1", gen |-> "g1", status |-> "claimed", gstatus |-> "active", attempt |-> 2, fence |-> 2, accepted |-> TRUE], [action |-> "ack", worker |-> "w1", gen |-> "g1", status |-> "succeeded", gstatus |-> "active", attempt |-> 2, fence |-> 2, accepted |-> TRUE], [action |-> "ingest", worker |-> "none", gen |-> "g2", status |-> "pending", gstatus |-> "pending", attempt |-> 0, fence |-> 2, accepted |-> TRUE], [action |-> "claim", worker |-> "w1", gen |-> "g2", status |-> "claimed", gstatus |-> "pending", attempt |-> 1, fence |-> 3, accepted |-> TRUE], [action |-> "ack", worker |-> "w1", gen |-> "g2", status |-> "succeeded", gstatus |-> "active", attempt |-> 1, fence |-> 3, accepted |-> TRUE]>>

VARIABLES tpos, tsub, tflip

tvars == <<gStatus, activated, reconcile, pointer, status, attempt, expired,
            fence, phase, target, wTok, wFence, wSweep, wEpoch, rowEpoch,
            epoch, owed, stale, orphan, budget, tpos, tsub, tflip>>

TraceDone == tpos > Len(TraceLog)

Rec == IF TraceDone
       THEN [action |-> "done", worker |-> "none", gen |-> "g1",
             status |-> "none", gstatus |-> "none", attempt |-> 0,
             fence |-> 0, accepted |-> FALSE]
       ELSE TraceLog[tpos]

PostMatches(g) ==
    /\ status'[g] = Rec.status
    /\ gStatus'[g] = Rec.gstatus
    /\ attempt'[g] = Rec.attempt
    /\ fence' = Rec.fence

TraceInit == Init /\ tpos = 1 /\ tsub = FALSE /\ tflip = FALSE

TClaimSnapshot ==
    /\ Rec.action = "claim" /\ ~tsub
    /\ \E w \in Workers :
        /\ Rec.worker = w
        /\ ClaimSnapshot(w)
        /\ target'[w] = Rec.gen
    /\ tsub' = TRUE
    /\ UNCHANGED <<tpos, tflip>>

TClaimCommit ==
    /\ Rec.action = "claim" /\ tsub /\ Rec.accepted
    /\ \E w \in Workers :
        /\ Rec.worker = w
        /\ ClaimCommit(w)
        /\ phase'[w] = "held"
        /\ PostMatches(Rec.gen)
    /\ tsub' = FALSE
    /\ tpos' = tpos + 1
    /\ UNCHANGED tflip

THolder ==
    /\ Rec.action \in {"heartbeat", "ack", "retry", "fail"} /\ ~tsub
    /\ \E w \in Workers :
        /\ Rec.worker = w
        /\ target[w] = Rec.gen
        /\ Rec.accepted = FenceAccepts(w, Rec.gen)
        /\ \/ Rec.action = "heartbeat" /\ Heartbeat(w)
           \/ Rec.action = "ack" /\ Ack(w)
           \/ Rec.action = "retry" /\ Retry(w)
           \/ Rec.action = "fail" /\ Fail(w)
        /\ PostMatches(Rec.gen)
    /\ tpos' = tpos + 1
    /\ UNCHANGED <<tsub, tflip>>

TSupersede ==
    /\ Rec.action = "supersede" /\ ~tsub /\ Rec.accepted
    /\ \E w \in Workers :
        /\ Rec.worker = w
        /\ target[w] = Rec.gen
        /\ Heartbeat(w) \/ Ack(w)
        /\ status'[Rec.gen] = "superseded"
        /\ PostMatches(Rec.gen)
    /\ tpos' = tpos + 1
    /\ UNCHANGED <<tsub, tflip>>

\* Environment steps carry no holder: worker is "none" and none of them is
\* a fenced holder write, so accepted is TRUE.
TEnvironment ==
    /\ Rec.action \in {"ingest", "expire", "reproject", "recovery_replay",
                        "retention"}
    /\ Rec.worker = "none" /\ Rec.accepted
    /\ ~tsub
    /\ LET g == Rec.gen IN
        /\ \/ Rec.action = "ingest" /\ Ingest /\ g = "g2"
           \/ Rec.action = "expire" /\ (Stall(g) \/ AbandonedExpire(g))
           \/ Rec.action = "reproject" /\ Reproject(g)
           \/ Rec.action = "recovery_replay" /\ RecoveryReplay(g)
           \/ Rec.action = "retention" /\ Retention(g)
        /\ PostMatches(g)
    /\ tpos' = tpos + 1
    /\ UNCHANGED <<tsub, tflip>>

TraceStep == TClaimSnapshot \/ TClaimCommit \/ THolder \/ TSupersede
             \/ TEnvironment

TraceNext ==
    IF TraceDone
    THEN /\ tflip' = ~tflip
         /\ UNCHANGED <<gStatus, activated, reconcile, pointer, status,
                        attempt, expired, fence, phase, target, wTok, wFence,
                        wSweep, wEpoch, rowEpoch, epoch, owed, stale, orphan,
                        budget, tpos, tsub>>
    ELSE TraceStep

TraceSpec == TraceInit /\ [][TraceNext]_tvars

TraceTypeOK ==
    /\ tpos \in 1..(Len(TraceLog) + 1)
    /\ tsub \in BOOLEAN
    /\ tflip \in BOOLEAN
=============================================================================
