---- MODULE MutantBatchFairnessDropsSourceRank ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #11891).
\* Drops reducer_source_inflight_count and reducer_source_fair_rank from
\* ORDER BY, letting a noisy source fill a domain's slots ahead of quiet sources.
\* Expected TLC verdict: Invariant BatchFairnessOrder is violated
EXTENDS ReducerBatch
ScoreWithoutSourceRank(r, domRank, srcRank, srcInf, domInf) ==
    LET ra == ReclaimRank(r)
        da == IsSearchDoc(r)
        df == domRank[r]
        di == domInf[DomainOf(r)]
    IN ((((ra * 2 + da) * 8 + df) * 8 + di) * 16 + updatedAt[r]) * 8 + IdOrder(r)
====
