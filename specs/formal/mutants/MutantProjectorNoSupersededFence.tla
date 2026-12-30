---- MODULE MutantProjectorNoSupersededFence ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The queue without either #7130 fence: the claim sweep has no
\* superseded-generation branch and Ack activates a superseded generation.
\* Either fence alone keeps the properties, so the mutant removes both.
\* Expected TLC verdict: Action property SupersededIsTerminal is violated
EXTENDS ProjectorGeneration
NewerWorkSupersedableOnly(g) ==
    /\ status[g] \in {"pending", "retrying", "dead_letter"}
    /\ gStatus[g] \in {"pending", "failed"}
    /\ \E h \in Gens : Older(g, h) /\ Present(h)
NeverRefusesActivation(g) == FALSE
====
