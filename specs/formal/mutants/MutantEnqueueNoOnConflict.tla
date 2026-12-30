---- MODULE MutantEnqueueNoOnConflict ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Drops ON CONFLICT (work_item_id) DO NOTHING: duplicate enqueue raises 23505.
\* Expected TLC verdict: Invariant NoEnqueueError is violated
EXTENDS ProjectorDuplicateEnqueue
NoOnConflict == FALSE
====
