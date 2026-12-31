---- MODULE MutantProjectorFenceNotBumped ----
\* Seeded mutant for scripts/tests/test-verify-formal-specs.sh (#12040).
\* The claim without claimed_scope_fence: the fence row is never advanced.
\* Expected TLC verdict: Action property ScopeFenceMonotonic is violated
EXTENDS ProjectorGeneration
UnbumpedFence == fence
====
