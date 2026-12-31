---- MODULE MutantRefinalizeAttemptReset ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The refinalize re-enqueue before #11185: ON CONFLICT assigns
\* attempt_count = 0, so a stale holder's token can equal a newer claim's.
\* Expected TLC verdict: Invariant NoDoubleClaim is violated; with the .property cfg,
\* Action property AttemptNeverLowered is violated
EXTENDS ProjectorRefinalize
ResetRefinalizeAttempt == 0
====
