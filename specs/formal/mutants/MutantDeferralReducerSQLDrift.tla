---- MODULE MutantDeferralReducerSQLDrift ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #5046, #5848).
\* Go retryable() exempts the readiness class, but SQL reducerClaimAttemptCountCaseSQL
\* omits it, so every non-counting retry still advances attempt_count.
\* Expected TLC verdict: Action property NonCountingRefundPreserved is violated
EXTENDS NonCountingDeferral
SQLDropsClass(cls) == FALSE
====
