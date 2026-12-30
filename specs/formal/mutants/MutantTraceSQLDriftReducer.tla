---- MODULE MutantTraceSQLDriftReducer ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12387).
\* Simulates reducer SQL drift: holder writes drop the
\* last_attempt_at = $token fence, and the trace records the stale Ack
\* the drifted SQL accepted. Trace validation must catch it through
\* the ghost claim epoch, exactly as MutantReducerNoTokenCheck does
\* for model checking.
\* Expected TLC verdict: Invariant StaleWriteNeverAccepted is violated
EXTENDS TraceReducerLease
FenceWithoutToken(w, r) == status[r] = "claimed" /\ ~dbExp[r]
MutantTraceLog == <<[action |-> "claim", worker |-> "w1", row |-> "r1", status |-> "claimed", tok |-> 1, accepted |-> TRUE], [action |-> "expire", worker |-> "none", row |-> "r1", status |-> "claimed", tok |-> 1, accepted |-> TRUE], [action |-> "claim", worker |-> "w2", row |-> "r1", status |-> "claimed", tok |-> 2, accepted |-> TRUE], [action |-> "ack", worker |-> "w1", row |-> "r1", status |-> "succeeded", tok |-> 2, accepted |-> TRUE]>>
====
