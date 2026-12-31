---- MODULE MutantBatchRankOnceNaiveRowNumber ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #3624).
\* Replaces SUM(peer_flag) - peer_flag with naive row_number() - 1 over
\* reps_ranked, which mis-ranks rows past non-member (#4137) or blocked peers.
\* Expected TLC verdict: Invariant RankOnceEquivalence is violated
EXTENDS ReducerBatch
NaiveRowNumberDomFairRank(r, repsSet, peerSet) ==
    Cardinality({q \in repsSet : DomainOf(q) = DomainOf(r) /\ AgeBefore(q, r)})
====
