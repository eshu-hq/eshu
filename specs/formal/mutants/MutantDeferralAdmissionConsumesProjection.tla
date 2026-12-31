---- MODULE MutantDeferralAdmissionConsumesProjection ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #10671).
\* Pre-#10671 bug: admission-timeout Fail checks the shared projection
\* attempt budget instead of the dedicated admission_wait_attempts budget.
\* Expected TLC verdict: Invariant AccountingSound is violated
EXTENDS NonCountingDeferral
SharedProjectionBudget(cause) ==
    CASE cause = "source_paced"         -> TRUE
      [] cause = "admission_timeout"    -> (ProjectionAttempts < MaxAttempts)
      [] cause = "projection_retryable" -> (ProjectionAttempts < MaxAttempts)
      [] OTHER                          -> FALSE
====
