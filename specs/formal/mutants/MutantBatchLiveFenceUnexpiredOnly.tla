---- MODULE MutantBatchLiveFenceUnexpiredOnly ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #11916).
\* Pre-#11916 bug: live_fence_keys filters claim_until > $1, ignoring expired
\* unready holders and letting pending siblings pass candidate into 23505.
\* Expected TLC verdict: Invariant RankOnceEquivalence is violated
EXTENDS ReducerBatch
UnexpiredLiveFenceOnly(r) ==
    \E f \in Rows : status[f] = "claimed" /\ ~appExp[f] /\ CKeyOf(f) = CKeyOf(r) /\ f # r
====
