---- MODULE MutantDeferralReducerClassUnregistered ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #5046, #5848).
\* A reducer readiness class omitted from nonCountingReducerRetryFailureClasses:
\* Go retryable() counts it toward MaxAttempts and dead-letters still-pending work.
\* Expected TLC verdict: Invariant AccountingSound is violated
EXTENDS NonCountingDeferral
UnregisteredClass(cls) == FALSE
====
