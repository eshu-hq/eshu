---- MODULE MutantDeferralSourcePacedSpendsAdmission ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040, #10882).
\* Source-paced deferral increments admission_wait_attempts instead of
\* source_paced_waits, spending the finite admission budget.
\* Expected TLC verdict: Action property NonCountingRefundPreserved is violated
EXTENDS NonCountingDeferral
SourcePacedSpendsAdmCounters(cause) ==
    /\ admWaits' = IF cause \in {"admission_timeout", "source_paced"}
                   THEN admWaits + 1 ELSE admWaits
    /\ UNCHANGED <<pacedWaits, baseline>>
====
