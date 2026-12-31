---- MODULE MutantReducerNoUniqueIndex ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Drops fact_work_items_reducer_live_lease_uniq, leaving only the snapshot conflict-key guard.
\* Expected TLC verdict: Invariant NoDoubleClaim is violated
EXTENDS ReducerLease
NoUniqueIndex(r) == TRUE
====
