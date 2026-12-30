---- MODULE MutantEnqueueSwallowsConflict ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Swallows inserts whenever any row already exists, starving disjoint keys.
\* Expected TLC verdict: Temporal properties were violated
EXTENDS ProjectorDuplicateEnqueue
InsertSwallowsWhenBusy(k) ==
    IF rowCount[k] = 0 /\ \A q \in Keys : rowCount[q] = 0
    THEN /\ rowCount' = [rowCount EXCEPT ![k] = 1]
         /\ status' = [status EXCEPT ![k] = "pending"]
         /\ attempt' = [attempt EXCEPT ![k] = 0]
         /\ notified' = notified + 1
         /\ UNCHANGED <<owner, enqueueErr>>
    ELSE UNCHANGED <<rowCount, status, attempt, owner, notified, enqueueErr>>
====
