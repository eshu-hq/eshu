---- MODULE MutantRefinalizeNoSiblingReclaim ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The claim without locked_claim_siblings: a stalled holder keeps its row
\* claimed and its heartbeat revives a second live lease on the scope.
\* Expected TLC verdict: Invariant NoDoubleClaim is violated
EXTENDS ProjectorRefinalize
KeptSiblingStatus(q) == status[q]
====
