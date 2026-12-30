---- MODULE MutantReducerNoTokenCheck ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Drops last_attempt_at = $token from the holder-side fence.
\* Expected TLC verdict: Invariant StaleWriteNeverAccepted is violated
EXTENDS ReducerLease
FenceWithoutToken(w, r) == status[r] = "claimed" /\ ~dbExp[r]
====
