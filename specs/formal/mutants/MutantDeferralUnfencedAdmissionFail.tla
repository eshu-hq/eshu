---- MODULE MutantDeferralUnfencedAdmissionFail ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Drops attempt_count from the Fail/Ack fence: a stale worker's Fail
\* overwrites the row and double-spends admission_wait_attempts under race.
\* Expected TLC verdict: Invariant StaleWriteNeverAccepted is violated
EXTENDS NonCountingDeferral
UnfencedStatusOnly(w) == status = "claimed"
====
