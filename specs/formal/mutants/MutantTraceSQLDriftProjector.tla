---- MODULE MutantTraceSQLDriftProjector ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12387).
\* Simulates projector SQL drift: holder writes drop the
\* attempt_count = $attempt fence, and the trace records the stale
\* Ack the drifted SQL accepted (activating the generation from a
\* superseded claim). Trace validation must catch it through the
\* ghost claim epoch, as MutantProjectorNoAttemptFence does for
\* model checking.
\* Expected TLC verdict: Invariant StaleWriteNeverAccepted is violated
EXTENDS TraceProjectorGeneration
FenceWithoutAttempt(w, g) == status[g] = "claimed"
MutantTraceLog == <<[action |-> "claim", worker |-> "w1", gen |-> "g1", status |-> "claimed", gstatus |-> "pending", attempt |-> 1, fence |-> 1, accepted |-> TRUE], [action |-> "expire", worker |-> "none", gen |-> "g1", status |-> "claimed", gstatus |-> "pending", attempt |-> 1, fence |-> 1, accepted |-> TRUE], [action |-> "claim", worker |-> "w2", gen |-> "g1", status |-> "claimed", gstatus |-> "pending", attempt |-> 2, fence |-> 2, accepted |-> TRUE], [action |-> "ack", worker |-> "w1", gen |-> "g1", status |-> "succeeded", gstatus |-> "active", attempt |-> 2, fence |-> 2, accepted |-> TRUE]>>
====
