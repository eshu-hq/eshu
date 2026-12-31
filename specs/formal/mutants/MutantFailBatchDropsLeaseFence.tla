---- MODULE MutantFailBatchDropsLeaseFence ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Drops claim_until > clock_timestamp() and last_attempt_at = $token from
\* retryReducerWorkQuery / failReducerWorkQuery inside FailBatch.
\* Expected TLC verdict: Invariant StaleWriteNeverAccepted is violated
EXTENDS ReducerFailBatch
UnfencedStatusOnly(i) == status[i] = "claimed"
====
