------------------------- MODULE NonCountingDeferral -------------------------
(***************************************************************************)
(* Non-counting deferral and split retry-budget accounting (#12040,        *)
(* contract row retry:non-counting-deferral). Models both:                 *)
(*                                                                         *)
(*  (1) Projector split budgets (mode = "projector"):                      *)
(*      - Claim (claimProjectorWorkQuery): increments attempt_count.       *)
(*      - Fail (ProjectorQueue.Fail / retryDecision):                      *)
(*          * retryKindProjection (retryProjectorWorkQuery): spends        *)
(*            projectionAttempts = attempt - admWaits - pacedWaits -       *)
(*            baseline; retries iff projectionAttempts < MaxAttempts, else *)
(*            dead-letters via failProjectorWorkQuery.                     *)
(*          * retryKindAdmission (retryProjectorWorkWithAdmissionWaitQuery):*)
(*            retries iff admWaits + 1 < AdmissionMaxAttempts, independent *)
(*            of projection budget, incrementing admission_wait_attempts;  *)
(*            dead-letters with admission_timeout on the Nth wait without  *)
(*            incrementing admWaits.                                       *)
(*          * retryKindSourcePaced                                         *)
(*            (retryProjectorWorkWithSourcePacedWaitQuery): always retries *)
(*            without dead-lettering, incrementing source_paced_waits and  *)
(*            never touching admission_wait_attempts.                      *)
(*      - Reopen (RecoveryReplay, Reproject, Refinalize):                  *)
(*            keeps attempt_count monotonic (never lowered), sets          *)
(*            replay_attempt_baseline = attempt_count (at least 1 on       *)
(*            terminal reopen), and resets both admWaits and pacedWaits to *)
(*            0 (live Reproject keeps counters as-is).                     *)
(*                                                                         *)
(*  (2) Reducer non-counting readiness classes (mode = "reducer"):         *)
(*      - Claim (reducerClaimAttemptCountCaseSQL): keeps attempt_count     *)
(*        when status = retrying and failure_class is non-counting, else   *)
(*        increments attempt_count + 1.                                    *)
(*      - Fail (ReducerQueue.failIntent / retryable / retryReducerWork-    *)
(*        Query / failReducerWorkQuery): non-counting classes always retry *)
(*        with last_requeue_reason = "readiness_wait"; counting classes    *)
(*        retry iff attempt_count < MaxAttempts with "retry_backoff".      *)
(*                                                                         *)
(* Properties:                                                             *)
(*  NoDoubleClaim: at most one accepted claim holder at any time.          *)
(*  StaleWriteNeverAccepted: a stale worker (wrong attempt fence) never    *)
(*      mutates status or increments admission/paced counters.             *)
(*  AccountingSound: counters stay non-negative, baseline + admWaits +     *)
(*      pacedWaits <= attempt (projectionAttempts >= 0), admWaits stays    *)
(*      under AdmissionMaxAttempts, source_paced never dead-letters, and   *)
(*      reducer non-counting deferrals never dead-letter.                  *)
(*  AttemptNeverLowered: attempt_count never decreases.                    *)
(*  NonCountingRefundPreserved: admission/source-paced retries refund      *)
(*      projectionAttempts without touching wrong counters; reopens start  *)
(*      fresh budgets cleanly; reducer non-counting claims keep attempt.   *)
(*                                                                         *)
(* Abstracted away: exponential backoff durations, multi-generation        *)
(* supersession (ProjectorGeneration), and waiting-table parking           *)
(* (ReducerFailBatch).                                                     *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS Workers, MaxAttempts, AdmissionMaxAttempts, MaxPacedWaits,
          MaxReopens, MaxStalls, MaxCrashes

None == "none"
Statuses == {"pending", "retrying", "claimed", "succeeded", "dead_letter"}
ProjCauses == {"projection_retryable", "admission_timeout", "source_paced"}
RedClasses == {"none", "counting", "non_counting"}
DeadClasses == {"none", "projection_retryable", "admission_timeout",
                "source_paced", "counting", "non_counting"}

VARIABLES
    mode,          \* "projector" or "reducer" (chosen at Init)
    status,        \* fact_work_items.status
    attempt,       \* attempt_count (monotonic claim fence)
    admWaits,      \* admission_wait_attempts (projector)
    pacedWaits,    \* source_paced_waits (projector)
    baseline,      \* replay_attempt_baseline (projector)
    lastClass,     \* failure_class (reducer)
    requeueReason, \* last_requeue_reason (reducer)
    deadClass,     \* failure_class on dead_letter
    expired,       \* claim_until <= $1
    phase,         \* worker phase: "idle" or "held"
    wTok,          \* attempt_count captured by worker's claim
    wEpoch,        \* ghost: worker claim epoch
    rowEpoch,      \* ghost: row's latest claim epoch
    epoch,         \* ghost: total claims so far
    stale,         \* ghost: stale write accepted
    lastOp,        \* ghost: label of last operation for action property
    pacedBudget,   \* environment bound on non-counting deferrals
    reopenBudget,  \* environment bound on projector reopens
    stallBudget,   \* environment bound on stalls
    crashBudget    \* environment bound on crashes

vars == <<mode, status, attempt, admWaits, pacedWaits, baseline, lastClass,
          requeueReason, deadClass, expired, phase, wTok, wEpoch, rowEpoch,
          epoch, stale, lastOp, pacedBudget, reopenBudget, stallBudget,
          crashBudget>>

Init ==
    /\ mode \in {"projector", "reducer"}
    /\ status = "pending"
    /\ attempt = 0
    /\ admWaits = 0
    /\ pacedWaits = 0
    /\ baseline = 0
    /\ lastClass = "none"
    /\ requeueReason = "none"
    /\ deadClass = "none"
    /\ expired = FALSE
    /\ phase = [w \in Workers |-> "idle"]
    /\ wTok = [w \in Workers |-> 0]
    /\ wEpoch = [w \in Workers |-> 0]
    /\ rowEpoch = 0
    /\ epoch = 0
    /\ stale = FALSE
    /\ lastOp = "init"
    /\ pacedBudget = MaxPacedWaits
    /\ reopenBudget = MaxReopens
    /\ stallBudget = MaxStalls
    /\ crashBudget = MaxCrashes

Ready == status \in {"pending", "retrying"} \/ (status = "claimed" /\ expired)

FenceAccepts(w) == status = "claimed" /\ attempt = wTok[w]

Release(w) ==
    phase' = [phase EXCEPT ![w] = "idle"]

\* --- Projector operators (factored for clean mutant overrides) -------------

ProjectionAttempts == attempt - admWaits - pacedWaits - baseline

ProjWillRetry(cause) ==
    CASE cause = "source_paced"         -> TRUE
      [] cause = "admission_timeout"    -> (admWaits + 1 < AdmissionMaxAttempts)
      [] cause = "projection_retryable" -> (ProjectionAttempts < MaxAttempts)
      [] OTHER                          -> FALSE

ApplyProjRetryCounters(cause) ==
    /\ admWaits' = IF cause = "admission_timeout" THEN admWaits + 1 ELSE admWaits
    /\ pacedWaits' = IF cause = "source_paced" THEN pacedWaits + 1 ELSE pacedWaits
    /\ UNCHANGED baseline

ProjReopenCounters(newAttempt) ==
    /\ baseline' = newAttempt
    /\ admWaits' = 0
    /\ pacedWaits' = 0

\* --- Reducer operators (factored for clean mutant overrides) ---------------

SQLReducerIsNonCounting(cls) == cls = "non_counting"
GoReducerIsNonCounting(cls) == cls = "non_counting"

GoReducerRetryable(cls, att) ==
    IF GoReducerIsNonCounting(cls) THEN TRUE ELSE att < MaxAttempts

ReducerClaimNextAttempt ==
    IF status = "retrying" /\ SQLReducerIsNonCounting(lastClass)
    THEN attempt ELSE attempt + 1

\* --- Actions ---------------------------------------------------------------

Claim(w) ==
    /\ phase[w] = "idle"
    /\ Ready
    /\ LET nextAtt == IF mode = "projector" THEN attempt + 1
                      ELSE ReducerClaimNextAttempt
       IN
        /\ status' = "claimed"
        /\ attempt' = nextAtt
        /\ expired' = FALSE
        /\ phase' = [phase EXCEPT ![w] = "held"]
        /\ wTok' = [wTok EXCEPT ![w] = nextAtt]
        /\ epoch' = epoch + 1
        /\ wEpoch' = [wEpoch EXCEPT ![w] = epoch + 1]
        /\ rowEpoch' = epoch + 1
        /\ lastOp' = IF mode = "reducer" /\ status = "retrying"
                     THEN IF lastClass = "non_counting"
                          THEN "red_reclaim_nc" ELSE "red_reclaim_c"
                     ELSE "claim"
    /\ UNCHANGED <<mode, admWaits, pacedWaits, baseline, lastClass,
                   requeueReason, deadClass, stale, pacedBudget,
                   reopenBudget, stallBudget, crashBudget>>

ProjFail(w, cause) ==
    /\ mode = "projector"
    /\ phase[w] = "held"
    /\ cause # "source_paced" \/ pacedBudget > 0
    /\ IF ~FenceAccepts(w)
       THEN /\ Release(w)
            /\ lastOp' = "rejected"
            /\ UNCHANGED <<status, attempt, admWaits, pacedWaits, baseline,
                           deadClass, expired, wTok, wEpoch, rowEpoch, epoch,
                           stale, pacedBudget>>
       ELSE /\ stale' = (stale \/ wEpoch[w] # rowEpoch)
            /\ IF ProjWillRetry(cause)
               THEN /\ status' = "retrying"
                    /\ ApplyProjRetryCounters(cause)
                    /\ deadClass' = deadClass
                    /\ pacedBudget' = IF cause = "source_paced"
                                      THEN pacedBudget - 1 ELSE pacedBudget
                    /\ lastOp' = CASE cause = "admission_timeout" -> "retry_adm"
                                   [] cause = "source_paced"      -> "retry_paced"
                                   [] OTHER                       -> "retry_proj"
               ELSE /\ status' = "dead_letter"
                    /\ deadClass' = cause
                    /\ pacedBudget' = IF cause = "source_paced"
                                      THEN pacedBudget - 1 ELSE pacedBudget
                    /\ lastOp' = IF cause = "admission_timeout"
                                 THEN "dl_adm" ELSE "dl_proj"
                    /\ UNCHANGED <<admWaits, pacedWaits, baseline>>
            /\ Release(w)
            /\ UNCHANGED <<attempt, expired, wTok, wEpoch, rowEpoch, epoch>>
    /\ UNCHANGED <<mode, lastClass, requeueReason, reopenBudget, stallBudget,
                   crashBudget>>

RedFail(w, cls) ==
    /\ mode = "reducer"
    /\ phase[w] = "held"
    /\ cls \in {"counting", "non_counting"}
    /\ cls # "non_counting" \/ pacedBudget > 0
    /\ IF ~FenceAccepts(w)
       THEN /\ Release(w)
            /\ lastOp' = "rejected"
            /\ UNCHANGED <<status, lastClass, requeueReason, deadClass,
                           stale, pacedBudget>>
       ELSE /\ stale' = (stale \/ wEpoch[w] # rowEpoch)
            /\ lastClass' = cls
            /\ IF GoReducerRetryable(cls, attempt)
               THEN /\ status' = "retrying"
                    /\ requeueReason' = IF GoReducerIsNonCounting(cls)
                                        THEN "readiness_wait"
                                        ELSE "retry_backoff"
                    /\ deadClass' = deadClass
                    /\ lastOp' = IF cls = "non_counting"
                                 THEN "red_retry_nc" ELSE "red_retry_c"
               ELSE /\ status' = "dead_letter"
                    /\ requeueReason' = requeueReason
                    /\ deadClass' = cls
                    /\ lastOp' = "red_dl"
            /\ pacedBudget' = IF cls = "non_counting"
                              THEN pacedBudget - 1 ELSE pacedBudget
            /\ Release(w)
    /\ UNCHANGED <<mode, attempt, admWaits, pacedWaits, baseline, expired,
                   wTok, wEpoch, rowEpoch, epoch, reopenBudget, stallBudget,
                   crashBudget>>

Ack(w) ==
    /\ phase[w] = "held"
    /\ IF FenceAccepts(w)
       THEN /\ status' = "succeeded"
            /\ stale' = (stale \/ wEpoch[w] # rowEpoch)
            /\ lastOp' = "ack"
       ELSE /\ lastOp' = "rejected"
            /\ UNCHANGED <<status, stale>>
    /\ Release(w)
    /\ UNCHANGED <<mode, attempt, admWaits, pacedWaits, baseline, lastClass,
                   requeueReason, deadClass, expired, wTok, wEpoch, rowEpoch,
                   epoch, pacedBudget, reopenBudget, stallBudget, crashBudget>>

ProjReopen(kind) ==
    /\ mode = "projector"
    /\ reopenBudget > 0
    /\ \/ (kind = "recovery_replay" /\ status = "dead_letter")
       \/ (kind = "reproject" /\ (status \in {"succeeded", "dead_letter"}
                                  \/ (status = "claimed" /\ expired)))
       \/ (kind = "refinalize" /\ status # "pending")
    /\ LET raiseToOne == (kind = "recovery_replay")
                         \/ (kind = "reproject" /\ status \in {"succeeded", "dead_letter"})
           newAtt == IF raiseToOne /\ attempt < 1 THEN 1 ELSE attempt
           resetCounters == (kind \in {"recovery_replay", "refinalize"})
                            \/ (kind = "reproject" /\ status \in {"succeeded", "dead_letter"})
       IN
        /\ status' = "pending"
        /\ attempt' = newAtt
        /\ expired' = FALSE
        /\ deadClass' = "none"
        /\ IF resetCounters
           THEN ProjReopenCounters(newAtt)
           ELSE UNCHANGED <<admWaits, pacedWaits, baseline>>
        /\ lastOp' = IF resetCounters THEN "reopen_reset" ELSE "reopen_live"
    /\ reopenBudget' = reopenBudget - 1
    /\ UNCHANGED <<mode, lastClass, requeueReason, phase, wTok, wEpoch,
                   rowEpoch, epoch, stale, pacedBudget, stallBudget, crashBudget>>

Crash(w) ==
    /\ phase[w] = "held" /\ crashBudget > 0
    /\ Release(w)
    /\ crashBudget' = crashBudget - 1
    /\ lastOp' = "crash"
    /\ UNCHANGED <<mode, status, attempt, admWaits, pacedWaits, baseline,
                   lastClass, requeueReason, deadClass, expired, wTok, wEpoch,
                   rowEpoch, epoch, stale, pacedBudget, reopenBudget,
                   stallBudget>>

Stall ==
    /\ status = "claimed" /\ ~expired /\ stallBudget > 0
    /\ expired' = TRUE
    /\ stallBudget' = stallBudget - 1
    /\ lastOp' = "stall"
    /\ UNCHANGED <<mode, status, attempt, admWaits, pacedWaits, baseline,
                   lastClass, requeueReason, deadClass, phase, wTok, wEpoch,
                   rowEpoch, epoch, stale, pacedBudget, reopenBudget,
                   crashBudget>>

HolderAlive ==
    \E w \in Workers : phase[w] = "held" /\ wEpoch[w] = rowEpoch

AbandonedExpire ==
    /\ status = "claimed" /\ ~expired /\ ~HolderAlive
    /\ expired' = TRUE
    /\ lastOp' = "expire"
    /\ UNCHANGED <<mode, status, attempt, admWaits, pacedWaits, baseline,
                   lastClass, requeueReason, deadClass, phase, wTok, wEpoch,
                   rowEpoch, epoch, stale, pacedBudget, reopenBudget,
                   stallBudget, crashBudget>>

Next ==
    \/ \E w \in Workers :
        \/ Claim(w) \/ Ack(w) \/ Crash(w)
        \/ \E c \in ProjCauses : ProjFail(w, c)
        \/ \E r \in {"counting", "non_counting"} : RedFail(w, r)
    \/ \E k \in {"recovery_replay", "reproject", "refinalize"} : ProjReopen(k)
    \/ Stall \/ AbandonedExpire

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
TypeOK ==
    /\ mode \in {"projector", "reducer"}
    /\ status \in Statuses
    /\ attempt \in Nat
    /\ admWaits \in Nat
    /\ pacedWaits \in Nat
    /\ baseline \in Nat
    /\ lastClass \in RedClasses
    /\ deadClass \in DeadClasses
    /\ phase \in [Workers -> {"idle", "held"}]

NoDoubleClaim ==
    Cardinality({w \in Workers : phase[w] = "held" /\ FenceAccepts(w)}) <= 1

StaleWriteNeverAccepted == ~stale

AccountingSound ==
    IF mode = "projector"
    THEN /\ baseline <= attempt
         /\ admWaits + pacedWaits + baseline <= attempt
         /\ admWaits < AdmissionMaxAttempts
         /\ deadClass # "source_paced"
         /\ (deadClass = "admission_timeout" => admWaits + 1 >= AdmissionMaxAttempts)
         /\ (deadClass = "projection_retryable" => ProjectionAttempts >= MaxAttempts)
         /\ (status = "retrying" /\ lastOp = "retry_proj") =>
                ProjectionAttempts < MaxAttempts
    ELSE /\ deadClass # "non_counting"
         /\ (status = "retrying" /\ lastClass = "counting") => attempt < MaxAttempts
         /\ (lastClass = "non_counting" => status # "dead_letter")

AttemptNeverLowered == [][attempt' >= attempt]_vars

NonCountingRefundPreserved ==
    [][
        /\ (lastOp' = "retry_adm" =>
                /\ admWaits' = admWaits + 1
                /\ pacedWaits' = pacedWaits
                /\ baseline' = baseline
                /\ attempt' = attempt)
        /\ (lastOp' = "retry_paced" =>
                /\ pacedWaits' = pacedWaits + 1
                /\ admWaits' = admWaits
                /\ baseline' = baseline
                /\ attempt' = attempt)
        /\ (lastOp' = "reopen_reset" =>
                /\ admWaits' = 0
                /\ pacedWaits' = 0
                /\ baseline' = attempt'
                /\ attempt' >= attempt)
        /\ (lastOp' = "red_reclaim_nc" => attempt' = attempt)
        /\ (lastOp' = "red_reclaim_c" => attempt' = attempt + 1)
    ]_vars
=============================================================================
