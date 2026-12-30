---- MODULE MutantDeferralReopenDropsBudgetReset ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #11182).
\* Reopen sets replay_attempt_baseline = attempt_count without resetting
\* admission_wait_attempts or source_paced_waits to 0, driving
\* ProjectionAttempts negative.
\* Expected TLC verdict: Invariant AccountingSound is violated
EXTENDS NonCountingDeferral
ReopenKeepsRefundCounters(newAttempt) ==
    /\ baseline' = newAttempt
    /\ UNCHANGED <<admWaits, pacedWaits>>
====
