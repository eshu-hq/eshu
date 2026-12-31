---- MODULE MutantEnqueueClobbersOnConflict ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Replaces DO NOTHING with DO UPDATE SET status='pending', attempt_count=0.
\* Expected TLC verdict: Action property ExistingRowPreserved is violated
EXTENDS ProjectorDuplicateEnqueue
InsertClobbersExisting(k) ==
    /\ rowCount' = [rowCount EXCEPT ![k] = 1]
    /\ status' = [status EXCEPT ![k] = "pending"]
    /\ attempt' = [attempt EXCEPT ![k] = 0]
    /\ owner' = [owner EXCEPT ![k] = None]
    /\ notified' = notified + 1
    /\ UNCHANGED enqueueErr
====
