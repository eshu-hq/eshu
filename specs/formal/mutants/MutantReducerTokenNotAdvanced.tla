---- MODULE MutantReducerTokenNotAdvanced ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The claim keeps last_attempt_at instead of advancing it.
\* Expected TLC verdict: Action property TokenMonotonic is violated
EXTENDS ReducerLease
SameTok(r) == tok[r]
====
