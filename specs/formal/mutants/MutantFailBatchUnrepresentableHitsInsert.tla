---- MODULE MutantFailBatchUnrepresentableHitsInsert ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #11297).
\* Passes an unrepresentable blocking set through to SQL INSERT instead of
\* refusing it under the 2000-byte budget before Postgres raises 54000.
\* Expected TLC verdict: Invariant UnrepresentableClean is violated
EXTENDS ReducerFailBatch
UnrepCallsInsert(c) ==
    CASE c = "narrow_fit"      -> [act |-> "park", bytes |-> 300,  kept |-> 2]
      [] c = "narrow_wide"     -> [act |-> "park", bytes |-> 1800, kept |-> 3]
      [] c = "unrepresentable" -> [act |-> "park", bytes |-> 5200, kept |-> 1]
      [] OTHER                 -> [act |-> "none", bytes |-> 0,    kept |-> 0]
====
