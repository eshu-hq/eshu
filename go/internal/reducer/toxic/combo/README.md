# toxiccombo

## Purpose

Phase 3 toxic-combination detector co-hosted inside
`DomainAWSRelationshipMaterialization` (`#12306`, option D2-OPT-A). Joins
post-commit graph signals per EC2 host across public/indirect exposure, L7 WAF
posture/bypass, explicit IMDSv1 posture, broad instance-profile IAM grants,
unrestricted internet egress, lateral reachability, SSM inventory, and
code/IaC repository CVEs or end-of-life runtimes (`go/internal/eol`).

## Contracts

- **Conservative uncertainty**: `IMDSv2Required == nil` (unknown) NEVER emits
  `imdsv1_enabled`; safe public hosts behind `protected_l7` WAF with IMDSv2
  enforced and no risky compounding factors emit zero findings.
- **Explicit collector provenance**: missing SSM or repository/IaC coverage is
  surfaced in `omitted_collectors` rather than treated as clean.
- **Retraction order**: cross-generation commits write current findings then
  retract prior generations; same-generation refreshes retract before rewrite.

## Observability

Structured log `"toxic combination phase 3 completed"` carries counts only
(`scope_id`, `generation_id`, `host_count`, `evaluated_host_count`,
`finding_count`, `critical_count`, `high_count`, `skip_retract`,
`same_gen_refresh`) inside `DomainAWSRelationshipMaterialization`.
