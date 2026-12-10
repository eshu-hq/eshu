# Cloud Resource Ownership Postgres Lookup

## Purpose

`storage/postgres/cloud/ownership` loads active `ci.workflow_image_evidence`
facts matching private ECR registry hosts for
`DomainCloudResourceOwnershipCorrelation` (issue #12462).

## Query & Index Contract

- Joins `ingestion_scopes` (`ingestion_scopes_source_idx`), `scope_generations`,
  and `fact_records` (`fact_records_collector_status_active_idx`).
- Filters to active Git repository scopes, non-tombstone
  `ci.workflow_image_evidence` facts, `evidence_class = 'workflow_image_ref'`,
  `command_kind IN ('docker_build', 'docker_buildx', 'docker_push', 'docker_tag')`,
  and registry host matching the requested `<account_id>.dkr.ecr.<region>.amazonaws.com`
  hosts (further narrowed to canonical `<host>/<repository_path>` ECR keys when
  target keys are supplied).
- Strictly bounded by `LIMIT` (`DefaultMaxWorkflowImageRows = 10_000`) fetching
  `limit + 1` rows to report `truncated = true` explicitly rather than scanning
  unboundedly.
