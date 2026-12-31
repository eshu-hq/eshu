---- MODULE MutantBatchFairnessDropsDomainRank ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #3385).
\* Drops reducer_domain_fair_rank from the batch ordering keys, letting an
\* older high-volume domain monopolize slots and starve newer domains.
\* Expected TLC verdict: Invariant BatchFairnessOrder is violated
EXTENDS ReducerBatch
ScoreWithoutDomainRank(r, domRank, srcRank, srcInf, domInf) ==
    LET ra == ReclaimRank(r)
        da == IsSearchDoc(r)
        si == srcInf[SourceOf(r)]
        sf == srcRank[r]
        di == domInf[DomainOf(r)]
    IN (((((ra * 2 + da) * 8 + si) * 2 + sf) * 8 + di) * 16 + updatedAt[r]) * 8 + IdOrder(r)
====
