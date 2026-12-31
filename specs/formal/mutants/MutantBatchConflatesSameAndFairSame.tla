---- MODULE MutantBatchConflatesSameAndFairSame ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #3624, #4137).
\* Drops claimed_running_first from w_same, letting an older pending sibling
\* beat an expired claimed holder on the same conflict key.
\* Expected TLC verdict: Invariant RankOnceEquivalence is violated
EXTENDS ReducerBatch
FairSameAsSameRN1(r, repsSet) ==
    ~\E q \in repsSet : CKeyOf(q) = CKeyOf(r) /\ FairSameOrderBefore(q, r)
====
