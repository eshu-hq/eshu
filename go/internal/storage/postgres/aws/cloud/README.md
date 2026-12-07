# postgres/aws/cloud

Postgres read adapters for AWS reducer cross-scope joins:

| Type | Port Implemented | Purpose |
|---|---|---|
| `RelationshipTargetStore` | `cloudjoin.SiblingTargetLoader`, `cloudjoin.SiblingScopeLister` | Lists sibling AWS scopes within `(account_id, region)` via `ingestion_scopes_aws_account_region_idx` and loads active `aws_resource` target facts matching ARNs, `resource_id`s, or `correlation_anchors` via `fact_records_aws_resource_target_keys_v1_idx`. |
| `ECSTfstateStore` | `cloudjoin.ECSTfstateLookup` | Bounded read over active `terraform_state_resource` rows (`aws_ecs_service`) via `fact_records_terraform_state_ecs_service_name_idx` and `ingestion_scopes_active_state_snapshot_idx`, resolving owning repositories via `tfstatebackend.Resolver` and extracting `attributes.arn` with AWS v5 `attributes.id` (`arn:%`) fallback. |

## Gotchas / invariants

- **Strict account + region isolation:** `RelationshipTargetStore` requires both `AccountID` and `Region` without embedded colons, and enforces exact `(account_id, region)` equality on canonical 3-part `aws:<account>:<region>` and 4-part `aws:<account>:<region>:<slice>` scope IDs while excluding `ExcludeScopeID`.
- **Generic-plan index stability:** `batchedSiblingTargetFactsQuery` keeps `fact.scope_id` matching in the outer join against `active_scopes` while filtering inside `matched_facts` solely on `fact_kind = 'aws_resource' AND fact_kind = $3 AND NOT is_tombstone AND eshu_aws_resource_target_keys_v1(payload) && $4::text[]`, keeping both custom and cached generic plans anchored on `fact_records_aws_resource_target_keys_v1_idx`.
- **Real `terraform_state_resource` schema & fail-closed incomplete reads:** `terraform_state_resource` facts do not carry `repo_id` or `path`; `ECSTfstateStore` delegates repo ownership to `BackendResolver` (setting `RepoAmbiguous = true` on `tfstatebackend.ErrAmbiguousOwner`), filters `ingestion_scopes.active_generation_id` and `scope_generations.status = 'active'` with `LIMIT $2` inside the `LATERAL` probe anchored via `OFFSET 0` on `fact_records_terraform_state_ecs_service_name_idx` so superseded generations are never materialized unboundedly, and fetches `limit + 1` rows with `Complete = false` when truncated so binding never guesses over a partial or ambiguous state set.
- **Query telemetry labels:** `RelationshipTargetStore` and `ECSTfstateStore` stamp bounded `db.WithQuerySummary` read names (`aws_relationship_candidate_sibling_scopes`, `aws_relationship_load_sibling_targets`, and `aws_ecs_list_tfstate_claims`) onto the context passed to `QueryContext`.
- **No direct dependency on reducer root:** this package imports only the shared `reducer/cloudjoin` contract leaf and `relationships/tfstatebackend`.
