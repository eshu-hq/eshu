------------------------- MODULE ProjectorGeneration -------------------------
(***************************************************************************)
(* Projector claim, lease, ack supersession, reopen and generation        *)
(* retention for ONE scope with two generations, g1 older than g2, each   *)
(* with its canonical projector row (#12040). Actions name the SQL they   *)
(* model and follow what it does:                                          *)
(*                                                                         *)
(*  ClaimSnapshot/ClaimCommit  claimProjectorWorkQuery (sweep + pool).    *)
(*      Snapshot: supersedable set, candidate pool (in-flight guard,      *)
(*      oldest-ready row, reclaim rank first), snapshot claim fence.      *)
(*      Commit: the sweep locks and supersedes what still matches, the    *)
(*      candidate lock re-checks the row and claim_fence.fence =          *)
(*      pool.snapshot_fence (#7115), then claims (attempt_count + 1),     *)
(*      bumps the fence and reclaims expired siblings to retrying.        *)
(*  Heartbeat  supersedeRunningProjectorWorkQuery, then                   *)
(*             heartbeatProjectorWorkQuery (no claim_until check)          *)
(*  Ack        ProjectorQueue.Ack: one transaction; ackProjectorWorkItem- *)
(*             Query (no claim_until check), obsolete supersede, active   *)
(*             supersede, activate unless superseded, else roll back and  *)
(*             markProjectorAckSupersededQuery                             *)
(*  Fail       failProjectorWorkQuery incl. the #7978 spared generation    *)
(*  Reproject  reprojectActiveGenerationQuery / reprojectReopenedCTE:     *)
(*             a terminal row keeps GREATEST(attempt_count, 1), a live    *)
(*             (expired-lease) row keeps attempt_count (ReprojectAttempt) *)
(*  RecoveryReplay  replayFailedWorkItemsTemplate: GREATEST(attempt, 1),   *)
(*             never a superseded generation (#7130 fence)                 *)
(*  Retention  TargetedCandidateLock + LockAndRecheckCandidateWork + the  *)
(*             cascade delete: superseded or never-activated failed, not  *)
(*             the active pointer, no claimed/running/retrying work, plus *)
(*             no pending work for the failed class when                  *)
(*             RetentionSparesPendingWork is TRUE (#12049).               *)
(*  RetentionPredrainFence  FenceFailedGenerationForPredrain (#12049):    *)
(*             before committing irreversible fact/supports deletions in  *)
(*             predrainChunkBatch, durably transitions an eligible        *)
(*             never-activated failed generation and its dead_letter row  *)
(*             to superseded so concurrent replay/refinalize cannot       *)
(*             revive a truncated generation.                             *)
(*                                                                         *)
(* lease_owner is one literal per process kind ("projector", "ingester"), *)
(* so every worker shares it. The fence is the row (work_item_id) plus     *)
(* attempt_count, and attempt_count is never lowered: this is the queue   *)
(* after the #11185 fix (row-scoped fence; reproject and refinalize keep  *)
(* attempt_count). Before it, the reproject reset to 0 let a stale holder *)
(* match a newer claim; MutantProjectorAttemptReset keeps that trace red. *)
(* The refinalize writer and its sibling row are in ProjectorRefinalize.  *)
(* The projector compares claim_until only against the app clock ($1), so *)
(* one lease flag (expired) is enough.                                     *)
(*                                                                         *)
(* Properties, fixed before the first TLC run:                            *)
(*  NoDoubleClaim: (a) at most one worker holds a claim the row's SQL     *)
(*      fence would accept; (b) at most one row of the scope is claimed   *)
(*      with an unexpired lease.                                          *)
(*  FencingMonotonic: (a) StaleWriteNeverAccepted, the queue accepts a    *)
(*      heartbeat, ack, retry or fail only from the newest claim of the   *)
(*      row (ghost epoch ground truth); (b) the scope claim fence never   *)
(*      decreases and every claim bumps it.                               *)
(*  NoOrphanActivation: the active pointer names an active generation; at *)
(*      most one generation is active; every activation comes from an Ack *)
(*      of the row's newest claim; a superseded generation never comes   *)
(*      back.                                                              *)
(*  NoLostReopen: a reopen (reproject or recovery replay) leaves the row  *)
(*      owing a run that starts after it. Safety: an owing row is never   *)
(*      succeeded and never deleted. Liveness: the debt is paid by a      *)
(*      claim after the request, by a newer generation superseding the    *)
(*      row, or by a dead letter (only an operator replay reopens it).    *)
(*                                                                         *)
(* Abstracted away: claimed vs running; the write-start marker (#7469),   *)
(* delta vs full (#7473) and the delta-baseline refusal; source fairness, *)
(* admission budgets, waits and journals; the zombie heal (it re-opens    *)
(* the same canonical row and keeps attempt_count); updated_at ordering   *)
(* is approximated by generation order; retention age cutoffs are a       *)
(* nondeterministic "old enough"; one scope.                              *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS Workers, MaxStalls, MaxCrashes, MaxReprojects, MaxRecoveries,
          MaxRetries, MaxFails,
          \* eshu-hq/eshu#12049: TRUE is the SQL as built (retention spares
          \* pending work on failed, never-activated generations). FALSE
          \* models the pre-#12049 bug and is kept for the seeded mutant.
          RetentionSparesPendingWork

None == "none"
Gens == {"g1", "g2"}
Older(g, h) == g = "g1" /\ h = "g2"

VARIABLES
    gStatus,   \* scope_generations.status, or "absent"/"deleted"
    activated, \* activated_at IS NOT NULL
    reconcile, \* reconcile_requested_at later than reconcile_projected_at
    pointer,   \* ingestion_scopes.active_generation_id
    status,    \* the generation's projector row status, or "absent"/"deleted"
    attempt,   \* attempt_count, the row fence
    expired,   \* claim_until <= $1
    fence,     \* projector_scope_claim_fences.fence
    phase,     \* worker phase: "idle", "snap", "held"
    target,    \* generation whose row the worker snapshotted or holds
    wTok,      \* attempt_count the worker's claim returned
    wFence,    \* snapshot fence the worker read
    wSweep,    \* rows the worker's snapshot found supersedable
    wEpoch,    \* ghost: claim epoch the worker holds
    rowEpoch,  \* ghost: epoch of the row's newest claim
    epoch,     \* ghost: claims so far
    owed,      \* ghost: a reopen waits for a run that starts after it
    stale,     \* ghost: the queue accepted a write from a superseded claim
    orphan,    \* ghost: a generation was activated by a superseded claim
    budget     \* environment budgets

vars == <<gStatus, activated, reconcile, pointer, status, attempt, expired,
          fence, phase, target, wTok, wFence, wSweep, wEpoch, rowEpoch, epoch,
          owed, stale, orphan, budget>>

Init ==
    /\ gStatus = [g \in Gens |-> IF g = "g1" THEN "pending" ELSE "absent"]
    /\ activated = [g \in Gens |-> FALSE]
    /\ reconcile = [g \in Gens |-> FALSE]
    /\ pointer = None
    /\ status = [g \in Gens |-> IF g = "g1" THEN "pending" ELSE "absent"]
    /\ attempt = [g \in Gens |-> 0]
    /\ expired = [g \in Gens |-> FALSE]
    /\ fence = 0
    /\ phase = [w \in Workers |-> "idle"]
    /\ target = [w \in Workers |-> None]
    /\ wTok = [w \in Workers |-> 0]
    /\ wFence = [w \in Workers |-> 0]
    /\ wSweep = [w \in Workers |-> {}]
    /\ wEpoch = [w \in Workers |-> 0]
    /\ rowEpoch = [g \in Gens |-> 0]
    /\ epoch = 0
    /\ owed = [g \in Gens |-> FALSE]
    /\ stale = FALSE
    /\ orphan = FALSE
    /\ budget = [stall |-> MaxStalls, crash |-> MaxCrashes,
                 reproject |-> MaxReprojects, recovery |-> MaxRecoveries,
                 retry |-> MaxRetries, fail |-> MaxFails, ingest |-> 1]

Present(g) == status[g] \notin {"absent", "deleted"}
LiveLease(g) == status[g] = "claimed" /\ ~expired[g]
ExpiredClaim(g) == status[g] = "claimed" /\ expired[g]

\* supersedable_projector_generations: branch 1 (stale pending/failed
\* generation behind a newer one with projector work) or branch 2 (a
\* superseded generation's claimable rows).
Supersedable(g) ==
    \/ /\ status[g] \in {"pending", "retrying", "dead_letter"}
       /\ gStatus[g] \in {"pending", "failed"}
       /\ \E h \in Gens : Older(g, h) /\ Present(h)
    \/ /\ gStatus[g] = "superseded"
       /\ (status[g] \in {"pending", "retrying"} \/ ExpiredClaim(g))

Ready(g) == status[g] \in {"pending", "retrying"} \/ ExpiredClaim(g)

\* reclaim_rank, then age (generation order stands in for updated_at).
RanksBefore(h, g) ==
    \/ ExpiredClaim(h) /\ ~ExpiredClaim(g)
    \/ ExpiredClaim(h) = ExpiredClaim(g) /\ Older(h, g)

\* candidate_pool: claimable, not supersedable, no live sibling lease, and
\* the scope's oldest ready row.
InPool(g) ==
    /\ Ready(g)
    /\ ~Supersedable(g)
    /\ \A h \in Gens \ {g} : ~LiveLease(h)
    /\ \A h \in Gens \ {g} : (Ready(h) /\ ~Supersedable(h)) => ~RanksBefore(h, g)

\* Workers poll the claim statement whether or not a row is claimable, and
\* the sweep half runs on every poll. A poll with no candidate (target None)
\* still sweeps; one with nothing to sweep either is a no-op and is omitted.
ClaimSnapshot(w) ==
    /\ phase[w] = "idle"
    /\ \E g \in {h \in Gens : InPool(h)} \cup
               (IF \E h \in Gens : InPool(h) THEN {} ELSE {None}) :
        /\ g = None => \E h \in Gens : Supersedable(h)
        /\ phase' = [phase EXCEPT ![w] = "snap"]
        /\ target' = [target EXCEPT ![w] = g]
        /\ wFence' = [wFence EXCEPT ![w] = fence]
        /\ wSweep' = [wSweep EXCEPT ![w] = {h \in Gens : Supersedable(h)}]
    /\ UNCHANGED <<gStatus, activated, reconcile, pointer, status, attempt,
                   expired, fence, wTok, wEpoch, rowEpoch, epoch, owed, stale,
                   orphan, budget>>

\* The sweep's lock step re-checks the generation and work rows it locks.
SweepStillMatches(h) ==
    /\ gStatus[h] \in {"pending", "failed", "superseded"}
    /\ status[h] \in {"pending", "retrying", "dead_letter"} \/ ExpiredClaim(h)

\* The candidate lock re-checks the row's own predicates and the fence.
CandidateLocks(w, g) == Ready(g) /\ fence = wFence[w]

\* claimed_scope_fence: every claim bumps the scope's fence.
NextFence == fence + 1

ClaimCommit(w) ==
    /\ phase[w] = "snap"
    /\ LET g == target[w]
           swept == {h \in wSweep[w] : SweepStillMatches(h)}
           status1 == [h \in Gens |-> IF h \in swept THEN "superseded" ELSE status[h]]
           gStatus1 == [h \in Gens |->
                          IF h \in swept /\ gStatus[h] \in {"pending", "failed"}
                          THEN "superseded" ELSE gStatus[h]]
           won == g # None /\ CandidateLocks(w, g)
       IN
        /\ gStatus' = gStatus1
        /\ IF won
           THEN /\ status' = [h \in Gens |->
                                IF h = g THEN "claimed"
                                ELSE IF status1[h] = "claimed" /\ expired[h]
                                     THEN "retrying" ELSE status1[h]]
                /\ attempt' = [attempt EXCEPT ![g] = @ + 1]
                /\ expired' = [expired EXCEPT ![g] = FALSE]
                /\ fence' = NextFence
                /\ phase' = [phase EXCEPT ![w] = "held"]
                /\ wTok' = [wTok EXCEPT ![w] = attempt[g] + 1]
                /\ epoch' = epoch + 1
                /\ wEpoch' = [wEpoch EXCEPT ![w] = epoch + 1]
                /\ rowEpoch' = [rowEpoch EXCEPT ![g] = epoch + 1]
                /\ owed' = [h \in Gens |->
                              IF h = g \/ h \in swept THEN FALSE ELSE owed[h]]
                /\ UNCHANGED target
           ELSE /\ status' = status1
                /\ owed' = [h \in Gens |-> IF h \in swept THEN FALSE ELSE owed[h]]
                /\ phase' = [phase EXCEPT ![w] = "idle"]
                /\ target' = [target EXCEPT ![w] = None]
                /\ UNCHANGED <<attempt, expired, fence, wTok, epoch, wEpoch,
                               rowEpoch>>
    /\ wSweep' = [wSweep EXCEPT ![w] = {}]
    /\ UNCHANGED <<activated, reconcile, pointer, wFence, stale, orphan, budget>>

\* lease_owner = $owner AND attempt_count = $attempt AND work_item_id = $id
\* AND status IN ('claimed', 'running'); no claim_until predicate. g is the
\* worker's target, so the row id conjunct is the choice of g.
FenceAccepts(w, g) == status[g] = "claimed" /\ attempt[g] = wTok[w]

Release(w) ==
    /\ phase' = [phase EXCEPT ![w] = "idle"]
    /\ target' = [target EXCEPT ![w] = None]

\* Heartbeat stops work whose generation is superseded, or pending behind
\* a newer generation; otherwise it renews the lease.
Heartbeat(w) ==
    /\ phase[w] = "held"
    /\ LET g == target[w] IN
        IF ~FenceAccepts(w, g)
        THEN /\ Release(w)
             /\ UNCHANGED <<gStatus, activated, reconcile, pointer, status,
                            attempt, expired, fence, wTok, wFence, wSweep,
                            wEpoch, rowEpoch, epoch, owed, stale, orphan,
                            budget>>
        ELSE IF \/ gStatus[g] = "superseded"
                \/ gStatus[g] = "pending" /\ \E h \in Gens : Older(g, h) /\ Present(h)
             THEN /\ status' = [status EXCEPT ![g] = "superseded"]
                  /\ gStatus' = [gStatus EXCEPT ![g] = "superseded"]
                  /\ owed' = [owed EXCEPT ![g] = FALSE]
                  /\ stale' = (stale \/ wEpoch[w] # rowEpoch[g])
                  /\ Release(w)
                  /\ UNCHANGED <<activated, reconcile, pointer, attempt, expired,
                                 fence, wTok, wFence, wSweep, wEpoch, rowEpoch,
                                 epoch, orphan, budget>>
             ELSE /\ expired' = [expired EXCEPT ![g] = FALSE]
                  /\ stale' = (stale \/ wEpoch[w] # rowEpoch[g])
                  /\ UNCHANGED <<gStatus, activated, reconcile, pointer, status,
                                 attempt, fence, phase, target, wTok, wFence,
                                 wSweep, wEpoch, rowEpoch, epoch, owed, orphan,
                                 budget>>

\* activateProjectorGenerationQuery's status <> 'superseded' (#7130).
ActivationRefused(g) == gStatus[g] = "superseded"

\* ProjectorQueue.Ack as one transaction.
Ack(w) ==
    /\ phase[w] = "held"
    /\ LET g == target[w]
           current == wEpoch[w] = rowEpoch[g]
           \* supersedeProjectorObsoleteGenerationsQuery: older pending or
           \* failed generations; only their pending, retrying, failed and
           \* dead_letter rows, and a generation only through a row it
           \* superseded.
           obsolete == {h \in Gens : /\ Older(h, g)
                                     /\ gStatus[h] \in {"pending", "failed"}
                                     /\ gStatus[g] \in {"pending", "active"}
                                     /\ status[h] \in {"pending", "retrying", "dead_letter"}}
       IN
        IF ~FenceAccepts(w, g)
        THEN \* zero rows matched: ErrProjectorClaimRejected, rollback.
             /\ Release(w)
             /\ UNCHANGED <<gStatus, activated, reconcile, pointer, status,
                            attempt, expired, fence, wTok, wFence, wSweep,
                            wEpoch, rowEpoch, epoch, owed, stale, orphan, budget>>
        ELSE IF ActivationRefused(g)
             THEN \* activate refused: rollback, then mark the row superseded.
                  /\ status' = [status EXCEPT ![g] = "superseded"]
                  /\ owed' = [owed EXCEPT ![g] = FALSE]
                  /\ stale' = (stale \/ ~current)
                  /\ Release(w)
                  /\ UNCHANGED <<gStatus, activated, reconcile, pointer, attempt,
                                 expired, fence, wTok, wFence, wSweep, wEpoch,
                                 rowEpoch, epoch, orphan, budget>>
             ELSE /\ gStatus' = [h \in Gens |->
                                   IF h = g THEN "active"
                                   ELSE IF h \in obsolete \/ gStatus[h] = "active"
                                        THEN "superseded" ELSE gStatus[h]]
                  /\ status' = [h \in Gens |->
                                  IF h = g THEN "succeeded"
                                  ELSE IF h \in obsolete THEN "superseded"
                                  ELSE status[h]]
                  \* A generation this Ack supersedes owes nothing: its
                  \* reopen is obsolete once a newer generation is active.
                  /\ owed' = [h \in Gens |->
                                IF h \in obsolete \/ (h # g /\ gStatus[h] = "active")
                                THEN FALSE ELSE owed[h]]
                  /\ activated' = [activated EXCEPT ![g] = TRUE]
                  /\ reconcile' = [reconcile EXCEPT ![g] = FALSE]
                  /\ pointer' = g
                  /\ stale' = (stale \/ ~current)
                  /\ orphan' = (orphan \/ ~current)
                  /\ Release(w)
                  /\ UNCHANGED <<attempt, expired, fence, wTok, wFence, wSweep,
                                 wEpoch, rowEpoch, epoch, budget>>

Retry(w) ==
    /\ phase[w] = "held" /\ budget.retry > 0
    /\ LET g == target[w] IN
        /\ IF FenceAccepts(w, g)
           THEN /\ status' = [status EXCEPT ![g] = "retrying"]
                /\ stale' = (stale \/ wEpoch[w] # rowEpoch[g])
           ELSE UNCHANGED <<status, stale>>
        /\ Release(w)
    /\ budget' = [budget EXCEPT !.retry = @ - 1]
    /\ UNCHANGED <<gStatus, activated, reconcile, pointer, attempt, expired,
                   fence, wTok, wFence, wSweep, wEpoch, rowEpoch, epoch, owed,
                   orphan>>

\* failProjectorWorkQuery: a spared #7978 re-open keeps its generation active
\* with its pointer; otherwise the generation fails and loses the pointer.
Fail(w) ==
    /\ phase[w] = "held" /\ budget.fail > 0
    /\ LET g == target[w]
           spared == gStatus[g] = "active" /\ activated[g] /\ reconcile[g]
       IN
        /\ IF FenceAccepts(w, g)
           THEN /\ status' = [status EXCEPT ![g] = "dead_letter"]
                /\ gStatus' = [gStatus EXCEPT ![g] =
                                 IF ~spared /\ @ \in {"pending", "active"}
                                 THEN "failed" ELSE @]
                /\ pointer' = IF ~spared /\ pointer = g THEN None ELSE pointer
                /\ owed' = [owed EXCEPT ![g] = FALSE]
                /\ stale' = (stale \/ wEpoch[w] # rowEpoch[g])
           ELSE UNCHANGED <<status, gStatus, pointer, owed, stale>>
        /\ Release(w)
    /\ budget' = [budget EXCEPT !.fail = @ - 1]
    /\ UNCHANGED <<activated, reconcile, attempt, expired, fence, wTok, wFence,
                   wSweep, wEpoch, rowEpoch, epoch, orphan>>

Crash(w) ==
    /\ phase[w] = "held" /\ budget.crash > 0
    /\ Release(w)
    /\ budget' = [budget EXCEPT !.crash = @ - 1]
    /\ UNCHANGED <<gStatus, activated, reconcile, pointer, status, attempt,
                   expired, fence, wTok, wFence, wSweep, wEpoch, rowEpoch,
                   epoch, owed, stale, orphan>>

HolderAlive(g) ==
    \E w \in Workers : phase[w] = "held" /\ target[w] = g /\ wEpoch[w] = rowEpoch[g]

AbandonedExpire(g) ==
    /\ LiveLease(g) /\ ~HolderAlive(g)
    /\ expired' = [expired EXCEPT ![g] = TRUE]
    /\ UNCHANGED <<gStatus, activated, reconcile, pointer, status, attempt,
                   fence, phase, target, wTok, wFence, wSweep, wEpoch, rowEpoch,
                   epoch, owed, stale, orphan, budget>>

Stall(g) ==
    /\ LiveLease(g) /\ budget.stall > 0
    /\ expired' = [expired EXCEPT ![g] = TRUE]
    /\ budget' = [budget EXCEPT !.stall = @ - 1]
    /\ UNCHANGED <<gStatus, activated, reconcile, pointer, status, attempt,
                   fence, phase, target, wTok, wFence, wSweep, wEpoch, rowEpoch,
                   epoch, owed, stale, orphan>>

\* The collector commits g2 with its projector row.
Ingest ==
    /\ budget.ingest > 0 /\ gStatus["g2"] = "absent"
    /\ gStatus' = [gStatus EXCEPT !["g2"] = "pending"]
    /\ status' = [status EXCEPT !["g2"] = "pending"]
    /\ budget' = [budget EXCEPT !.ingest = 0]
    /\ UNCHANGED <<activated, reconcile, pointer, attempt, expired, fence,
                   phase, target, wTok, wFence, wSweep, wEpoch, rowEpoch, epoch,
                   owed, stale, orphan>>

\* reprojectReopenedCTE after #11185: a terminal row keeps at least 1 and
\* never goes down; an expired-lease row keeps its count.
ReprojectAttempt(g) ==
    IF status[g] \in {"succeeded", "dead_letter"}
    THEN IF attempt[g] >= 1 THEN attempt[g] ELSE 1
    ELSE attempt[g]

Reproject(g) ==
    /\ budget.reproject > 0
    /\ gStatus[g] = "active" /\ activated[g] /\ pointer = g
    /\ Present(g)
    /\ ~(status[g] \in {"pending", "retrying"} \/ LiveLease(g))
    /\ attempt' = [attempt EXCEPT ![g] = ReprojectAttempt(g)]
    /\ status' = [status EXCEPT ![g] = "pending"]
    /\ reconcile' = [reconcile EXCEPT ![g] = TRUE]
    /\ owed' = [owed EXCEPT ![g] = TRUE]
    /\ budget' = [budget EXCEPT !.reproject = @ - 1]
    /\ UNCHANGED <<gStatus, activated, pointer, expired, fence, phase, target,
                   wTok, wFence, wSweep, wEpoch, rowEpoch, epoch, stale, orphan>>

RecoveryReplay(g) ==
    /\ budget.recovery > 0
    /\ status[g] = "dead_letter" /\ gStatus[g] # "superseded"
    /\ status' = [status EXCEPT ![g] = "pending"]
    /\ attempt' = [attempt EXCEPT ![g] = IF @ >= 1 THEN @ ELSE 1]
    /\ owed' = [owed EXCEPT ![g] = TRUE]
    /\ budget' = [budget EXCEPT !.recovery = @ - 1]
    /\ UNCHANGED <<gStatus, activated, reconcile, pointer, expired, fence,
                   phase, target, wTok, wFence, wSweep, wEpoch, rowEpoch, epoch,
                   stale, orphan>>

\* live_work: claimed/running/retrying for any class, plus pending for the
\* failed class under the #12049 fix.
RetentionProtects(g) ==
    status[g] \in {"claimed", "retrying"}
    \/ (RetentionSparesPendingWork /\ gStatus[g] = "failed" /\ status[g] = "pending")

RetentionPredrainFence(g) ==
    /\ gStatus[g] = "failed" /\ ~activated[g]
    /\ pointer # g
    /\ ~RetentionProtects(g)
    /\ gStatus' = [gStatus EXCEPT ![g] = "superseded"]
    /\ status' = [status EXCEPT ![g] = IF @ = "dead_letter" THEN "superseded" ELSE @]
    /\ UNCHANGED <<activated, reconcile, pointer, attempt, expired, fence,
                   phase, target, wTok, wFence, wSweep, wEpoch, rowEpoch, epoch,
                   owed, stale, orphan, budget>>

Retention(g) ==
    /\ \/ gStatus[g] = "superseded"
       \/ gStatus[g] = "failed" /\ ~activated[g]
    /\ pointer # g
    /\ ~RetentionProtects(g)
    /\ gStatus' = [gStatus EXCEPT ![g] = "deleted"]
    /\ status' = [status EXCEPT ![g] = "deleted"]
    /\ UNCHANGED <<activated, reconcile, pointer, attempt, expired, fence,
                   phase, target, wTok, wFence, wSweep, wEpoch, rowEpoch, epoch,
                   owed, stale, orphan, budget>>

Next ==
    \/ \E w \in Workers :
        \/ ClaimSnapshot(w) \/ ClaimCommit(w) \/ Heartbeat(w) \/ Ack(w)
        \/ Retry(w) \/ Fail(w) \/ Crash(w)
    \/ \E g \in Gens :
        \/ AbandonedExpire(g) \/ Stall(g) \/ Reproject(g)
        \/ RecoveryReplay(g) \/ RetentionPredrainFence(g) \/ Retention(g)
    \/ Ingest

Fairness ==
    /\ \A w \in Workers :
        /\ WF_vars(ClaimSnapshot(w))
        /\ WF_vars(ClaimCommit(w))
        /\ WF_vars(Ack(w))
    /\ \A g \in Gens : WF_vars(AbandonedExpire(g))

Spec == Init /\ [][Next]_vars /\ Fairness

-----------------------------------------------------------------------------
TypeOK ==
    /\ gStatus \in [Gens -> {"absent", "pending", "active", "superseded", "failed", "deleted"}]
    /\ status \in [Gens -> {"absent", "pending", "retrying", "claimed", "succeeded",
                            "dead_letter", "superseded", "deleted"}]
    /\ pointer \in Gens \cup {None}
    /\ phase \in [Workers -> {"idle", "snap", "held"}]

AcceptedHolders(g) ==
    {w \in Workers : phase[w] = "held" /\ target[w] = g /\ FenceAccepts(w, g)}

NoDoubleClaim ==
    /\ \A g \in Gens : Cardinality(AcceptedHolders(g)) <= 1
    /\ Cardinality({g \in Gens : LiveLease(g)}) <= 1

StaleWriteNeverAccepted == ~stale

ScopeFenceMonotonic ==
    [][/\ fence' >= fence
       /\ (epoch' # epoch) => fence' > fence]_vars

NoOrphanActivation ==
    /\ pointer # None => gStatus[pointer] = "active"
    /\ Cardinality({g \in Gens : gStatus[g] = "active"}) <= 1
    /\ ~orphan

SupersededIsTerminal ==
    [][\A g \in Gens : gStatus[g] = "superseded" => gStatus'[g] \in {"superseded", "deleted"}]_vars

NoLostReopenSafety ==
    \A g \in Gens : owed[g] => status[g] \notin {"succeeded", "deleted"}

NoLostReopenLiveness == \A g \in Gens : owed[g] ~> ~owed[g]
=============================================================================
