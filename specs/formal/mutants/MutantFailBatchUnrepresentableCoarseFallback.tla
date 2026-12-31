---- MODULE MutantFailBatchUnrepresentableCoarseFallback ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #11297).
\* Falls back to the coarse {scope_id, generation_id} key on Unrepresentable,
\* which reopens the waiter in a tight spin loop while the fence stays closed.
\* Expected TLC verdict: Invariant UnrepresentableClean is violated
EXTENDS ReducerFailBatch
UnrepCoarseFallback(c) ==
    CASE c = "narrow_fit"      -> [act |-> "park",   bytes |-> 300,  kept |-> 2]
      [] c = "narrow_wide"     -> [act |-> "park",   bytes |-> 1800, kept |-> 3]
      [] c = "unrepresentable" -> [act |-> "coarse", bytes |-> 100,  kept |-> 0]
      [] OTHER                 -> [act |-> "none",   bytes |-> 0,    kept |-> 0]
====
