---- MODULE MutantFailBatchNoPrefixBound ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #11297).
\* Pre-#11297 bug: wide blocking set is inserted unbounded and SQLSTATE 54000
\* aborts FailBatch fatally.
\* Expected TLC verdict: Invariant NoFatal54000 is violated
EXTENDS ReducerFailBatch
UnboundedWideKey(c) ==
    CASE c = "narrow_fit"      -> [act |-> "park",  bytes |-> 300,  kept |-> 2]
      [] c = "narrow_wide"     -> [act |-> "park",  bytes |-> 4000, kept |-> 10]
      [] c = "unrepresentable" -> [act |-> "park",  bytes |-> 5200, kept |-> 1]
      [] OTHER                 -> [act |-> "none",  bytes |-> 0,    kept |-> 0]
No54000Catch == FALSE
====
