---- MODULE MutantReducerTriggerDropsReplay ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* Removes the 093/365 trigger: a flagged ACK lands succeeded.
\* Expected TLC verdict: Invariant NoLostReopenSafety is violated
EXTENDS ReducerLease
AckWithoutTrigger(w) ==
    /\ phase[w] = "held"
    /\ LET r == target[w] IN
        /\ IF FenceAccepts(w, r)
           THEN /\ status' = [status EXCEPT ![r] = "succeeded"]
                /\ flag' = [flag EXCEPT ![r] = FALSE]
                /\ stale' = (stale \/ wEpoch[w] # rowEpoch[r])
           ELSE UNCHANGED <<status, flag, stale>>
        /\ Release(w)
    /\ UNCHANGED <<tok, appExp, dbExp, wTok, wEpoch, rowEpoch, epoch, owed,
                   budget>>
====
