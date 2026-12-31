---- MODULE MutantProjectorNoAttemptFence ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The holder fence without attempt_count: a superseded claim's Ack
\* matches the row a newer claim holds and activates its generation.
\* Expected TLC verdict: Invariant NoOrphanActivation is violated; with the
\* .stale cfg, Invariant StaleWriteNeverAccepted is violated
EXTENDS ProjectorGeneration
RowOnlyFence(w, g) == status[g] = "claimed"
====
