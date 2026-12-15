# Incident–Finding Edge Writer

This package writes `(:Incident)-[:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding)`
edges for issue 12857. It also reads the finding candidates the matcher
needs. The contract is in `doc.go`.

## Ownership

`Writer` owns the claim, merge, retract, and release statements. `Index`
owns the exact and derived candidate reads. The reducer bridge package owns
the matching rules and calls both ports.

## Anchors And Bounds

The writes match `:Incident` and `:CloudSecurityFinding` by `uid`, so both
use the uid uniqueness constraints. The reads anchor on `finding_arn`,
`finding_id`, or the pair `account_id` and `finding_type`. Each read returns
at most eight rows, because the derived tier only needs one candidate or
proof of more than one.

## Retraction

The retract deletes only edges with this bridge's `evidence_source` whose
finding left the keep list. A deleted finding node also removes its edges
through `DETACH DELETE` in the finding writer.
