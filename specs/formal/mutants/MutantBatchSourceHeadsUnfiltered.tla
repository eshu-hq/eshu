---- MODULE MutantBatchSourceHeadsUnfiltered ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #11891).
\* Pre-#11891 bug: source_heads picks over reps_ranked before filtering to
\* admitted representatives, so a shadowed/blocked row steals rank 0.
\* Expected TLC verdict: Invariant RankOnceEquivalence is violated
EXTENDS ReducerBatch
UnfilteredSourceHeads(admittedSet, repsSet, pd) ==
    {r \in repsSet :
        ~\E q \in repsSet :
            DomainOf(q) = DomainOf(r) /\ SourceOf(q) = SourceOf(r) /\ FairSameOrderBefore(q, r)}
====
