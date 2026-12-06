---- MODULE MutantBatchPartialRollback ----
\* Seeded mutant for scripts/test-verify-formal-specs.sh (#12040).
\* Instead of rolling back the whole batch on a 23505 unique-index conflict,
\* commits non-conflicting rows from epqOK partially.
\* Expected TLC verdict: Invariant BatchAtomicity is violated
EXTENDS ReducerBatch
PartialCommitOn23505(w, epqOK) ==
    IF UniqueLeaseIndexAllowsBatch(epqOK)
    THEN /\ status' = [r \in Rows |-> IF r \in epqOK THEN "claimed" ELSE status[r]]
         /\ appExp' = [r \in Rows |-> IF r \in epqOK THEN FALSE ELSE appExp[r]]
         /\ updatedAt' = [r \in Rows |-> IF r \in epqOK THEN 7 ELSE updatedAt[r]]
         /\ holder' = [r \in Rows |-> IF r \in epqOK THEN w ELSE holder[r]]
         /\ phase' = [phase EXCEPT ![w] = "held"]
         /\ snapBatch' = [snapBatch EXCEPT ![w] = {}]
         /\ heldRows' = [heldRows EXCEPT ![w] = epqOK]
         /\ UNCHANGED partialLeak
    ELSE LET safe == {r \in epqOK : ~\E o \in Rows \ {r} : CKeyOf(o) = CKeyOf(r) /\ status[o] = "claimed"} IN
         IF safe # {}
         THEN /\ status' = [r \in Rows |-> IF r \in safe THEN "claimed" ELSE status[r]]
              /\ appExp' = [r \in Rows |-> IF r \in safe THEN FALSE ELSE appExp[r]]
              /\ updatedAt' = [r \in Rows |-> IF r \in safe THEN 7 ELSE updatedAt[r]]
              /\ holder' = [r \in Rows |-> IF r \in safe THEN w ELSE holder[r]]
              /\ phase' = [phase EXCEPT ![w] = "held"]
              /\ snapBatch' = [snapBatch EXCEPT ![w] = {}]
              /\ heldRows' = [heldRows EXCEPT ![w] = safe]
              /\ partialLeak' = TRUE
         ELSE /\ phase' = [phase EXCEPT ![w] = "idle"]
              /\ snapBatch' = [snapBatch EXCEPT ![w] = {}]
              /\ UNCHANGED <<status, updatedAt, appExp, holder, heldRows, partialLeak>>
====
