---- MODULE MutantBatchNoUniqueIndex ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Drops fact_work_items_reducer_live_lease_uniq on ClaimBatch commit:
\* concurrent snapshot races commit two live leases on one conflict key.
\* Expected TLC verdict: Invariant NoDoubleClaim is violated
EXTENDS ReducerBatch
NoUniqueIndex(S) == TRUE
====
