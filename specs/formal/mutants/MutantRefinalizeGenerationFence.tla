---- MODULE MutantRefinalizeGenerationFence ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The fence before #11185: no work_item_id, so a holder's heartbeat or ack
\* matches any row of its generation with the same attempt_count.
\* Expected TLC verdict: Invariant StaleWriteNeverAccepted is violated
EXTENDS ProjectorRefinalize
GenerationScopedRows(w) ==
    {r \in Rows : status[r] = "claimed" /\ attempt[r] = wTok[w]}
====
