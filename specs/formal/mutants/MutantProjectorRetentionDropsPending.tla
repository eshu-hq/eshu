---- MODULE MutantProjectorRetentionDropsPending ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12049).
\* Pre-#12049 retention live_work: protects claimed/running/retrying only, so
\* retention deletes a failed, never-activated generation whose dead-letter
\* projector row was just replayed to pending.
\* Expected TLC verdict: Invariant NoLostReopenSafety is violated (and
\* Temporal properties were violated when checked against NoLostReopenLiveness).
EXTENDS ProjectorGeneration
====
