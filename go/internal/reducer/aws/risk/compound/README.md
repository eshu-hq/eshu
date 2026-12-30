# internal/reducer/aws/risk/compound

## Purpose

Phase 3 toxic-combination detector co-hosted inside
`DomainAWSRelationshipMaterialization` (option D2-OPT-A). Joins
post-commit graph signals per EC2 host across public/indirect exposure, L7 WAF
posture/bypass, explicit IMDSv1 posture, broad instance-profile IAM grants,
unrestricted internet egress, lateral reachability, SSM inventory, and
code/IaC repository CVEs or end-of-life runtimes (`go/internal/env/eol`).

## Contracts

- **Conservative uncertainty**: `IMDSv2Required == nil` (unknown) NEVER emits
  `imdsv1_enabled`; safe public hosts behind `protected_l7` WAF with IMDSv2
  enforced and no risky compounding factors emit zero findings.
- **Explicit collector provenance**: missing SSM or repository/IaC coverage is
  surfaced in `omitted_collectors` rather than treated as clean.
- **Scoped finding UID isolation**: `FindingUID(scopeID, ruleID, hostUID)` keys
  each finding to its owning EC2 scope so concurrent scopes never collide or
  steal ownership.
- **Retraction order**: cross-generation commits write current findings then
  retract stale prior-generation `:INVOLVES_RESOURCE` edges (on surviving and
  retired findings) before `DETACH DELETE` of prior-generation nodes;
  same-generation refreshes retract before rewrite.

## Cross-Domain Convergence Contract

- **Single writer per scope**: Phase 3 runs under
  `DomainAWSRelationshipMaterialization` solely for EC2 instances owned by
  `intent.ScopeID` (zero cross-domain write races, zero new worker lanes, zero
  Postgres schema migrations).
- **Read-committed convergence across sibling domains**: sibling-domain signals
  (`CAN_PERFORM_BROAD`, `SecurityGroupRule`, `SSMHost*`,
  `AdvisoryGroup`/`RuntimeDeclaration`) are read from committed Neo4j state and
  converge on subsequent EC2 scope generations or replays. Any optional domain
  absent at evaluation time is explicitly recorded in `omitted_collectors` ->
  `truth.omissions` rather than silently treated as safe.
- **Real-time drill-down**: `POST /api/v0/impact/host-blast-radius` queries live
  committed Neo4j edges directly across all six triage sections in real time.

## Observability

Structured log `"toxic combination phase 3 completed"` carries counts only
(`scope_id`, `generation_id`, `host_count`, `evaluated_host_count`,
`finding_count`, `critical_count`, `high_count`, `skip_retract`,
`same_gen_refresh`) inside `DomainAWSRelationshipMaterialization`.
