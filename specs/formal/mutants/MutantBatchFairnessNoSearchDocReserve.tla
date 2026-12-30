---- MODULE MutantBatchFairnessNoSearchDocReserve ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #10568).
\* Drops locked_search_doc_reserved, letting priority-0 backlogs starve
\* eshu_search_document work indefinitely.
\* Expected TLC verdict: Invariant BatchFairnessOrder is violated
EXTENDS ReducerBatch
EmptyReservedArm(cand) == {}
====
