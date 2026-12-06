---- MODULE MutantEnqueueNoOnConflict ----
\* Seeded mutant for scripts/test-verify-formal-specs.sh (#12040).
\* Drops ON CONFLICT (work_item_id) DO NOTHING: duplicate enqueue raises 23505.
\* Expected TLC verdict: Invariant NoEnqueueError is violated
EXTENDS ProjectorDuplicateEnqueue
InsertWithoutOnConflict(k) ==
    IF rowCount[k] = 0
    THEN /\ rowCount' = [rowCount EXCEPT ![k] = 1]
         /\ status' = [status EXCEPT ![k] = "pending"]
         /\ attempt' = [attempt EXCEPT ![k] = 0]
         /\ notified' = notified + 1
         /\ UNCHANGED <<owner, enqueueErr>>
    ELSE /\ enqueueErr' = TRUE
         /\ UNCHANGED <<rowCount, status, attempt, owner, notified>>
====
