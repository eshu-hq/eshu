---- MODULE MutantProjectorAttemptReset ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The reproject before #11185: a terminal row's attempt_count resets to 0,
\* so a stale holder's token can equal a newer claim's.
\* Expected TLC verdict: Invariant NoDoubleClaim is violated
EXTENDS ProjectorGeneration
PreFixReprojectAttempt(g) ==
    IF status[g] \in {"succeeded", "dead_letter"} THEN 0 ELSE attempt[g]
====
