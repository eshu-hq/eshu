--------------------- MODULE ProjectorDuplicateEnqueue ---------------------
(***************************************************************************)
(* Duplicate projector enqueue collapse and disjoint-generation progress   *)
(* (#12040, contract row claim:duplicate-enqueue). Each action names the   *)
(* SQL/Go path it models:                                                  *)
(*                                                                         *)
(*  EnqueueSnapshot / EnqueueCommit  ProjectorQueue.Enqueue and            *)
(*      enqueueProjectorWorkQuery (projector_queue.go,                     *)
(*      projector_queue_sql.go). Keys fact_work_items by deterministic     *)
(*      projectorWorkItemID(scope_id, generation_id) and ends in           *)
(*      ON CONFLICT (work_item_id) DO NOTHING. Split into snapshot and     *)
(*      atomic PK upsert so concurrent enqueuers race on the same key:     *)
(*      ON CONFLICT collapses duplicates without raising 23505 and leaves  *)
(*      any existing row untouched, while only the inserting caller        *)
(*      notifies wake.NotifyProjector (RowsAffected = 1).                  *)
(*  Claim / Ack  ProjectorQueue.Claim and ProjectorQueue.Ack, showing a    *)
(*      late duplicate enqueue never overwrites an in-flight or terminal   *)
(*      work item back to pending or lowers attempt_count.                 *)
(*                                                                         *)
(* Properties:                                                             *)
(*  AtMostOneRowPerKey: every (scope, generation) key maps to at most one  *)
(*      row in fact_work_items.                                            *)
(*  NoEnqueueError: duplicate enqueues never fail with 23505.              *)
(*  NoDoubleClaim: at most one worker holds a claim on each key.           *)
(*  ExistingRowPreserved: once a key exists, no transition resets an       *)
(*      in-flight or succeeded row to pending or lowers attempt_count.     *)
(*  RequestedKeysEventuallyLand: every enqueued key (including concurrent  *)
(*      disjoint keys) eventually reaches rowCount[k] = 1.                 *)
(*                                                                         *)
(* Abstracted away: generation lifecycle and retention                     *)
(* (ProjectorGeneration), refinalize sibling rows (ProjectorRefinalize),   *)
(* and admission/source-paced retry budgets (NonCountingDeferral). Each    *)
(* key represents one canonical (scope_id, generation_id) work_item_id.    *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS Keys, Enqueuers, Workers, MaxClaims

None == "none"
Statuses == {"absent", "pending", "claimed", "succeeded"}

VARIABLES
    rowCount,   \* number of fact_work_items rows for each work_item_id key
    status,     \* fact_work_items.status per key
    attempt,    \* attempt_count per key
    owner,      \* lease_owner holding the key, or None
    notified,   \* count of wake.NotifyProjector calls (RowsAffected = 1)
    enqueueErr, \* TRUE if an INSERT raised SQLSTATE 23505 (unique violation)
    requested,  \* ghost: key had at least one Enqueue requested
    ePhase,     \* enqueuer phase: "idle", "checked", "done"
    eTarget,    \* key the enqueuer targets
    eSawEmpty,  \* whether the enqueuer's snapshot saw rowCount[k] = 0
    wPhase,     \* worker phase: "idle", "held"
    wTarget,    \* key the worker holds
    claimsLeft  \* claim budget bounding worker loops

vars == <<rowCount, status, attempt, owner, notified, enqueueErr, requested,
          ePhase, eTarget, eSawEmpty, wPhase, wTarget, claimsLeft>>

Init ==
    /\ rowCount = [k \in Keys |-> 0]
    /\ status = [k \in Keys |-> "absent"]
    /\ attempt = [k \in Keys |-> 0]
    /\ owner = [k \in Keys |-> None]
    /\ notified = 0
    /\ enqueueErr = FALSE
    /\ requested = [k \in Keys |-> FALSE]
    /\ ePhase = [e \in Enqueuers |-> "idle"]
    /\ eTarget = [e \in Enqueuers |-> None]
    /\ eSawEmpty = [e \in Enqueuers |-> FALSE]
    /\ wPhase = [w \in Workers |-> "idle"]
    /\ wTarget = [w \in Workers |-> None]
    /\ claimsLeft = MaxClaims

\* enqueueProjectorWorkQuery: ON CONFLICT (work_item_id) DO NOTHING.
\* Inserts at pending with attempt 0 when absent (notifying once); leaves
\* any existing row untouched without error when present.
OnConflictDoNothing == TRUE

ApplyEnqueueInsert(k) ==
    IF rowCount[k] = 0
    THEN /\ rowCount' = [rowCount EXCEPT ![k] = 1]
         /\ status' = [status EXCEPT ![k] = "pending"]
         /\ attempt' = [attempt EXCEPT ![k] = 0]
         /\ notified' = notified + 1
         /\ UNCHANGED <<owner, enqueueErr>>
    ELSE IF OnConflictDoNothing
    THEN UNCHANGED <<rowCount, status, attempt, owner, notified, enqueueErr>>
    ELSE /\ enqueueErr' = TRUE
         /\ UNCHANGED <<rowCount, status, attempt, owner, notified>>

EnqueueSnapshot(e) ==
    /\ ePhase[e] = "idle"
    /\ \E k \in Keys :
        /\ ePhase' = [ePhase EXCEPT ![e] = "checked"]
        /\ eTarget' = [eTarget EXCEPT ![e] = k]
        /\ eSawEmpty' = [eSawEmpty EXCEPT ![e] = (rowCount[k] = 0)]
        /\ requested' = [requested EXCEPT ![k] = TRUE]
    /\ UNCHANGED <<rowCount, status, attempt, owner, notified, enqueueErr,
                   wPhase, wTarget, claimsLeft>>

EnqueueCommit(e) ==
    /\ ePhase[e] = "checked"
    /\ LET k == eTarget[e] IN ApplyEnqueueInsert(k)
    /\ ePhase' = [ePhase EXCEPT ![e] = "done"]
    /\ UNCHANGED <<requested, eTarget, eSawEmpty, wPhase, wTarget, claimsLeft>>

Claim(w) ==
    /\ wPhase[w] = "idle"
    /\ claimsLeft > 0
    /\ \E k \in Keys :
        /\ rowCount[k] >= 1
        /\ status[k] = "pending"
        /\ status' = [status EXCEPT ![k] = "claimed"]
        /\ attempt' = [attempt EXCEPT ![k] = @ + 1]
        /\ owner' = [owner EXCEPT ![k] = w]
        /\ wPhase' = [wPhase EXCEPT ![w] = "held"]
        /\ wTarget' = [wTarget EXCEPT ![w] = k]
        /\ claimsLeft' = claimsLeft - 1
    /\ UNCHANGED <<rowCount, notified, enqueueErr, requested,
                   ePhase, eTarget, eSawEmpty>>

Ack(w) ==
    /\ wPhase[w] = "held"
    /\ LET k == wTarget[w] IN
        /\ IF status[k] = "claimed" /\ owner[k] = w
           THEN /\ status' = [status EXCEPT ![k] = "succeeded"]
                /\ owner' = [owner EXCEPT ![k] = None]
           ELSE UNCHANGED <<status, owner>>
        /\ wPhase' = [wPhase EXCEPT ![w] = "idle"]
        /\ wTarget' = [wTarget EXCEPT ![w] = None]
    /\ UNCHANGED <<rowCount, attempt, notified, enqueueErr, requested,
                   ePhase, eTarget, eSawEmpty, claimsLeft>>

Next ==
    \/ \E e \in Enqueuers : EnqueueSnapshot(e) \/ EnqueueCommit(e)
    \/ \E w \in Workers : Claim(w) \/ Ack(w)

Fairness ==
    /\ \A e \in Enqueuers : WF_vars(EnqueueCommit(e))
    /\ \A w \in Workers : WF_vars(Ack(w))

Spec == Init /\ [][Next]_vars /\ Fairness

-----------------------------------------------------------------------------
TypeOK ==
    /\ rowCount \in [Keys -> Nat]
    /\ status \in [Keys -> Statuses]
    /\ attempt \in [Keys -> Nat]
    /\ owner \in [Keys -> Workers \cup {None}]
    /\ enqueueErr \in BOOLEAN
    /\ ePhase \in [Enqueuers -> {"idle", "checked", "done"}]
    /\ eTarget \in [Enqueuers -> Keys \cup {None}]
    /\ wPhase \in [Workers -> {"idle", "held"}]
    /\ wTarget \in [Workers -> Keys \cup {None}]

AtMostOneRowPerKey == \A k \in Keys : rowCount[k] <= 1

NoEnqueueError == ~enqueueErr

NoDoubleClaim ==
    \A k \in Keys :
        Cardinality({w \in Workers : wPhase[w] = "held" /\ wTarget[w] = k}) <= 1

ExistingRowPreserved ==
    [][\A k \in Keys :
        rowCount[k] >= 1 =>
            /\ attempt'[k] >= attempt[k]
            /\ (status[k] \in {"claimed", "succeeded"} => status'[k] # "pending")]_vars

RequestedKeysEventuallyLand ==
    \A k \in Keys : requested[k] ~> (rowCount[k] = 1)
=============================================================================
