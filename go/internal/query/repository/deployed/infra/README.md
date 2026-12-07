# Package infra (`repository/deployed/infra`)

Implements `GET /api/v0/repositories/{repo_id}/deployed-infrastructure` (`trace_repo_to_infrastructure`) and `BuildStorySummary` for live deployed infrastructure handles in `get_repo_story` and `get_service_story`.

## Responsibilities

- Validates `provider`, `account_id`, `region`, `resource_type`, `environment`, `include_dns` (default `true`), `limit` (`1..200`, default `50`), and keyset pagination `cursor` (`CursorKey` bound to canonical `repo_id` + filter digest, rejecting `{}` and malformed tokens with HTTP `400`).
- Enforces scoped-grant isolation: empty grants fail closed with HTTP `404` and zero backend reads (`selector.ResolveForRequestWithAccess` is never reached on empty grants); out-of-grant `{repo_id}` answers `404`; shared `ContainerImage` hops redact ungranted `WorkloadInstance`, `CloudResource`, and `DNSRecord` nodes.
- Executes six indexed-seek Neo4j queries (`RepoLookupCypher`, `RepoIaCDeployedInfraCypher`, `RepoDirectCloudResourcesCypher`, `RepoImageDeployedInfraCypher`, `RepoWorkloadDeployedInfraCypher`, and `RepoDNSRecordsCypher` — all registered in `go/internal/queryplan/testdata/source-coverage/second.yaml`, without `COUNT { ... } = 0` or unindexed flat `IN` predicates) and emits `query.repository_deployed_infrastructure` spans plus `eshu_dp_query_repo_deployed_infrastructure_*` metrics.
