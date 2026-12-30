---- MODULE MutantProjectorNoScopeFence ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The claim's lock step without the scope claim fence recheck (#7115):
\* two claimers with different snapshots each lease a row of the scope.
\* Expected TLC verdict: Invariant NoDoubleClaim is violated
EXTENDS ProjectorGeneration
RowOnlyCandidateLocks(w, g) == Ready(g)
====
