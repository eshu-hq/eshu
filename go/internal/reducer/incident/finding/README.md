# Incident–Security-Finding Bridge

This package owns the `(:Incident)-[:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding)`
bridge from issue 12857. It links a PagerDuty incident to the GuardDuty or
Security Hub finding that triggered it. The full contract is in `doc.go`.

## Ownership

| Piece | Owner |
| --- | --- |
| Matcher and key extraction | `match.go` in this package |
| Two-caller projector | `projector.go` in this package |
| Graph writer | `go/internal/storage/cypher/edge/writer/incidentfinding` |
| Finding-key side table | `go/internal/storage/postgres/incidentfinding` |
| Incident-side caller | `IncidentRoutingMaterializationHandler.FindingCorrelation` |
| Finding-side caller | the finding handler's `IncidentCorrelation` hook |

## Matching

Exact first: an exact `finding_arn` gives `finding_arn_exact`, and an exact
`finding_id` gives `finding_id_exact`. Both use `source_confidence` set to
`exact`. The bounded derived tier uses `account_type_time_window` with
`derived` confidence. It needs the same account, the same finding type, and
exactly one candidate within 15 minutes. More than one candidate writes zero
edges. Sample findings still link.

## Ordering

Both callers write an incident's full set under a fresh claim on the
`:Incident` node. This mirrors the `TRACKED_BY` protocol. The claim is taken
first, and candidates are read after that. So the last claim wins, and a
superseded write changes nothing. Finding retraction removes edges through
`DETACH DELETE`. Incident retraction removes them by `scope_id` and
`evidence_source`.

## Telemetry

Outcomes go to `eshu_dp_graph_bridge_writes_total`. The family is
`incident_security_finding`. The outcomes are `exact`, `derived`,
`ambiguous_skipped`, `unlinked`, and `fence_rejected`. Each projection also
writes one structured log line with the same counts.
