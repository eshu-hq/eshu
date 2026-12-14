# internal/query/iac

## Purpose

`internal/query/iac` owns the IaC-quality and replatforming handler family:
Terraform/IaC resource browse, dead-IaC scanning, unmanaged-cloud-resource
finding, IaC management status and its explanation, Terraform import plan
candidates, AWS runtime drift findings, and the four replatforming routes
(plan composition, ownership packets, drift/readiness rollups, and the active
AWS collector-scope selector inventory). It moved out of root package `query`
in #6642 Part A (the #6060 lane A query-root restructure) as one of the
handler families root's own README documents under "Handler structs".

## Layout

Twenty-eight production files moved here from root, keeping every
`replatforming_*.go`/`aws_runtime_drift.go` name and applying naming.md rule 2
(drop the directory-word stutter) to every `iac`/`iac_*` name:

| Root file (pre-move) | Leaf file |
| --- | --- |
| `iac.go` | `handler.go` |
| `iac_config_shape_hints.go` | `config_shape_hints.go` |
| `iac_import_mappings.go` | `import_mappings.go` |
| `iac_import_plan.go` | `import_plan.go` |
| `iac_inventory.go` | `inventory.go` |
| `iac_inventory_postgres.go` | `inventory_postgres.go` |
| `iac_management.go` | `management.go` |
| `iac_management_access.go` | `management_access.go` |
| `iac_management_safety.go` | `management_safety.go` |
| `iac_management_status.go` | `management_status.go` |
| `iac_management_surface.go` | `management_surface.go` |
| `iac_management_transform.go` | `management_transform.go` |
| `iac_reachability_store.go` | `reachability_store.go` |
| `iac_resources.go` | `resources.go` |
| `iac_resources_metrics.go` | `resources_metrics.go` |
| `iac_resources_scope.go` | `resources_scope.go` |
| `replatforming_*.go` (11 files), `aws_runtime_drift.go` | unchanged names |

New files added by the move: `capabilities.go` (Support() constructors and
the two Part C capability mirrors), `handler_tracing.go` (the
`tracing.HandlerTracer` seam), `drifted_attributes.go`
(`DriftedAttributesFromAWSEvidence`, moved from root's identically named
file), `main_test.go` (`TestMain` capability registration), and
`route_coverage_smoke_test.go` (six thin smoke tests, see Test Disposition).

Root keeps `iac_alias.go` (`//nolint:dirgate`): type aliases for every
pre-move exported type, the two Part C capability-string mirrors, and thin
forwarders for every family symbol a staying root file or test still needs.

## Naming

Every exported identifier that led with `IaC` dropped it (`IaCHandler` ->
`Handler`, `IaCManagementFilter` -> `ManagementFilter`, ...);
`PostgresIaCInventoryStore` and every `Replatforming*` export kept its name
because neither leads with the package word. Unexported names dropped a
leading `iac` the same way (`iacFirstNonEmpty` -> `firstNonEmpty`). A small
set of symbols that don't lead with `iac`/`IaC` were exported anyway because a
staying root forwarder or test fixture needs cross-package access to them:
the nine capability ID constants already led with a case that made this
moot, but `ManagementNextOffset`, `ManagementTruncated`,
`NormalizeManagementFindingSafety`, `NormalizeManagementFindingKinds`,
`AWSCloudRuntimeDriftDerivedStatus`, `AWSRuntimeDriftRowToManagement`,
`ReplatformingSelectorLabel`, `ReplatformingPlanRoute`, the eight
`ManagementStatus*` values, the six `FindingKind*` values, and the
`ReplatformingBlastGroup*`/`ReplatformingWave*`/`ReplatformingRollup*Key`
values were exported for that reason. `iacManagementSafetyGate` (a
constructor function) became `NewManagementSafetyGate` rather than
`ManagementSafetyGate` to avoid colliding with the type of the same rename.
`InventoryCandidate`, `InventorySearch`, `InventorySummary`, and
`InventoryFacet` (the `InventoryStore` interface's own parameter/return
types) were exported so any adapter -- including a root test double for
`resources_scope_auth_test.go`, which needs the genuine production
`AuthMiddlewareWithScopedTokens` and so cannot move -- can implement the
interface at all; before the move this was moot because every implementer
shared root's single package.

## Capabilities

This family owns eleven capability IDs (`DeadCapability`, `ManagementCapability`,
`ManagementStatusCapability`, `ManagementExplainCapability`,
`TerraformImportCapability`, `AWSRuntimeDriftFindingsCapability`,
`ResourcesCapability`, `ReplatformingOwnershipCapability`,
`ReplatformingRollupsCapability`, `ReplatformingPostureCapability`,
`ReplatformingRogueResourcesCapability`) and mirrors two it does not own
(`ReplatformingPlanReadinessCapability`, `ReplatformingSelectorInventoryCapability`,
registered by root's `contract_replatforming.go`, a Part C file this move does
not edit). `capabilities.go` declares each owned capability's `Support()`
contract; root's `capability_lockstep_iac_test.go` pins every owned
capability's string and `Support()` field-by-field against root's
`contract_capability_matrix.go` row, and pins both mirror strings equal to
root's private constants. Its `*querycontract.TruthLevel` field comparison
uses a `truthLevelPtrEqual` closure declared local to this test, not a
shared root helper: #6674 retired the shared one together with the
freshness lockstep test when root's contract rows adopted the leaf
capability constructors, so this test keeps its own copy until the same
adoption lands for this family's rows. `main_test.go`'s `TestMain` registers
all thirteen capabilities (eleven owned plus the two mirrors, the mirrors using a literal
`CapabilitySupport` rather than a `Support()` constructor since this package
does not own their registration) so `go test ./internal/query/iac` exercises
the same capability gate production does.

## Replatforming posture and rogue resources

`replatforming_posture.go` serves `GET /api/v0/replatforming/posture` and
`GET /api/v0/replatforming/rogue-resources`; `replatforming_posture_graph.go`
builds their Cypher. Both read `Handler.Graph` only (503 when it is nil) and
treat a CloudResource as IaC-managed when a `TerraformStateResource`
`APPLIED_AS` it, a Kubernetes node, PVC, ingress, gateway route, or external
secret is `BACKED_BY`/`EXPOSED_VIA`/`READS_REMOTE_SECRET` to it, or it carries
`managed_by = 'crossplane'` (the graph has no Crossplane-to-CloudResource
edge, which the posture `limitations` names). Each Kubernetes source label
is anchored in its own `EXISTS` pattern because NornicDB ignores `WHERE
k:Label` filters.

- Posture: one CloudResource aggregate grouped by (provider, account,
  resource type), capped at 5000 groups with truncation named in
  `limitations`, plus one single-row `COUNT {}` read of the IaC footprint
  labels. Ephemeral types (`portability.IsEphemeral`) always count toward
  `rogue_ephemeral_count` and enter totals and `by_resource_type` only with
  `include_ephemeral=true`.
- Rogue resources: a count plus a `SKIP $offset LIMIT $limit+1` page ordered
  by (account_id, resource_type, name, uid); the ephemeral exclusion is a
  Cypher parameter so `total_count`, `truncated`, and `next_offset` agree.
- Scoped callers bind `r.scope_id IN $allowed_scope_ids` on CloudResource and
  `n.repo_id IN $allowed_repository_ids OR n.scope_id IN $allowed_scope_ids`
  on footprint nodes; an empty grant answers with `no_backend_read` truth and
  zero graph reads.
- Portability tiers, target equivalents, and the ephemeral set come from the
  pure `portability` subpackage.

## Test disposition

Every test file that used a symbol this move made unexported in a different
package moved with its subject. Six routes this family's `Handler.Mount`
registers had no test left inside this directory once their production
callers stayed in root for a reason unrelated to this family (a genuine
production auth-middleware dependency, or the `openapi.go`/`contract_*.go`
files this move must not edit): `handleDeadIaC`,
`handleAWSRuntimeDriftFindings`, `handleReplatformingSelectors`,
`handleReplatformingRollups`, `handleReplatformingPlan`, and
`handleReplatformingOwnershipPackets` each have a thin smoke test in
`route_coverage_smoke_test.go` that only proves the route is mounted (a
non-404 response); their full behavioral coverage stays in root
(`aws_runtime_drift_test.go`, `replatforming_ownership_handler_test.go`,
`replatforming_plan_handler_test.go`, `replatforming_plan_waves_handler_test.go`,
`replatforming_rollups_handler_test.go`, `replatforming_selectors_handler_test.go`,
and the `dead_iac_*_test.go` family).

A handful of small test fixtures are duplicated rather than shared, because a
fixture's only home before the move was one package and it is now needed from
both sides of the package boundary: `fakeIaCManagementStore`
(iac/management_test.go and root's `replatforming_management_store_fake_test.go`),
`stubIaCResourceGraph`/`iacResourceNode`/`stubIaCInventoryStore`/
`newIaCResourceTestHandler`/`decodeIaCResourceList` (iac/resources_test.go,
iac/resources_current_test.go, and root's `resources_scope_auth_fakes_test.go`),
`rollupFinding`/`ownershipFinding` (iac/replatforming_ownership_test.go and
root's `replatforming_rollups_handler_test.go`/`replatforming_ownership_handler_test.go`),
and the graph-read-error sweep fixtures (`graphReadSweepCases`,
`assertGraphReadSweepResponse`, `fakeGraphReader`; iac/resources_graph_read_sweep_test.go
duplicates root's `graph_read_error_sweep_shared_test.go`/
`graph_reader_test_adapter_test.go`, the same pattern that file's own doc
comment documents for codequery). No fixture was hoisted to testutil;
each is a trimmed copy, not a byte-identical one (non-comment code lines:
`resources_scope_auth_fakes_test.go` 97 of 138, `replatforming_management_store_fake_test.go`
63 of 96, `resources_graph_read_sweep_test.go` 73 of 116).

## Exact-finding bounds

`POST /api/v0/iac/management-status` and `.../explain` cap
`finding.evidence` (and so `evidence_groups`) at 100 atoms and dedupe then cap
`service_candidates`, `environment_candidates`, and `dependency_paths` at 50
each, keeping the stored order's leading entries. A cut adds the
`evidence_truncated: ...` entry to `limitations`.

## Move evidence

Measured on this worktree's base `98e0f5b23`: a detached worktree at that
commit listed 2,709 top-level test names in root package `query`
(`go test ./internal/query/ -list '.*'`). After the move, root lists 2,634
names and this package lists 83 (77 moved plus 6 new smoke tests); root's net
change is 2,709 - 77 + 2 = 2,634, the +2 being two new pinning tests root
gained (`TestIaCCapabilityLockstep`, `TestIaCReplatformingCapabilityMirrorsMatchRoot`).
The union of root (2,634) and this package (83) is 2,717 = 2,709 + 8: every
one of base's 2,709 names is still selected somewhere (root or this package),
and the only 8 additions across the whole tree are the six named smoke tests
plus the two lockstep tests above. `go list -deps ./internal/query/iac`
contains no `github.com/eshu-hq/eshu/go/internal/query` entry, so the split
introduces no import cycle. `internal/query`'s dirgate row shrank from 361 to
334 non-test files (digest `a31cec4ac6d97abe6cb5305155e05e19f3aaa8a6a488e479058c5ae1d39e4d34`
-> `5bbe21cf7e39e9166e9a4713e20809ea17975954a2fc2e00ef4d8e9e6a18e586`,
`scripts/lib/dirgate-grandfather.tsv`); the new `iac/` directory (51 files: 50
`.go` -- 32 non-test -- plus `README.md`) carries no
naming-exemption row and passes `verify-dirgate.sh --all` on its own weight.

## Failed reads (#7674)

Every route answers a failed store or graph read with a fixed message per
step (for example `count unmanaged cloud resources failed` or `IaC resource
graph read failed`), never the backend error text. A server fault records the
error on the handler span (an `exception` event, span status Error with the
fixed message). A client cancel answers `499` with an
`eshu.request.client_canceled` event and no span error. A stale or timed-out
PostgreSQL reader answers the retryable `503` with `Retry-After` on every
route; before #7674 only `POST /api/v0/iac/dead` and the graph read of
`GET /api/v0/iac/resources` did. The selector inventory keeps its
`internal_error` envelope with capability and profiles. The replatforming
plan contract check answers `composed replatforming plan failed contract
validation` without the validation error, which quoted finding ids.
`server_failure*_test.go` covers each route and step. The operator contract is
in
[Selector And Read Failures](../../../../docs/public/reference/http-api/selector-and-read-failures.md#iac-read-failures).

## Dead-IaC selector errors

`POST /api/v0/iac/dead` resolves each `repo_id`/`repo_ids` selector against
the content catalog before reading findings. A reader fence on that catalog
read answers a retryable 503; any other failed catalog read is a server fault
and answers 500 with the fixed `repository selector lookup failed` body and an
error recorded on the `SpanQueryDeadIaC` handler span (#7626). An unmatched or
ambiguous selector keeps the route's 400. Before #7626 a failed catalog read
also answered 400 and echoed the backend error text.

## Dead-IaC request bounds

`POST /api/v0/iac/dead` bounds each request (#12048). The constants live in
`dead_bounds.go`:

- `deadIaCRequestMaxBytes` (1 MiB): `readDeadIaCRequest` reads the whole
  body through `http.MaxBytesReader` for this handler only, then decodes it
  with `querycontract.ReadJSON` unchanged. A larger body, trailing bytes after
  the first JSON value included, answers the existing 400 `invalid JSON`.
- `deadIaCMaxRepoIDs` (10) caps the selectors from `repo_id` plus `repo_ids`
  after trimming and string deduplication. It counts selectors, not resolved
  repositories: 11 aliases of one repository answer 400. More answers 400
  `repo_ids exceeds maximum` before selector resolution, so the rejection
  costs no catalog or content read.
- `deadFileLimit` (10,000 files per repository, before the IaC filter) caps
  the indexed files the content fallback will inspect per repository (#12052).
  `analyzeDeadIaCFromContent` lists every repository in scope first with limit
  `deadFileLimit + 1` (via narrow `ListRepoFilePaths` when supported, falling
  back to `ListRepoFiles`); if any repository returns more than `deadFileLimit`
  rows, it returns `errDeadIaCFileLimitExceeded` before issuing any content
  fetch, and the handler answers 422 with a fixed body and no findings
  (`eshu.query.dead_iac.rejected_bound = "file_limit"`). Like
  `deadIaCContentMaxBytes`, this bound never truncates: analyzing a partial
  file set could report referenced artifacts as dead. The materialized path
  never lists repository files and is not affected.
- `deadIaCContentMaxBytes` (128 MiB) caps the IaC file content bytes the
  content fallback scans. `analyzeDeadIaCFromContent` fetches blank-content
  files in bounded batches of `deadIaCContentBatchSize` (180 paths per call,
  using narrow `GetFileBodies` when supported and falling back to
  `ContentStore.GetFileContents`, yielding <= 584 store statements at the
  10-repo x 10,000-file bound) and checks `ctx.Err()` before and during each
  batch. It streams compose files first so compose service names are known
  before reference scanning, passes each batch straight into
  `iacreachability.StreamAnalyzer.AddFile` without retaining file bodies across
  batches, checks the byte budget incrementally as each batch lands (returning
  `errDeadIaCContentBudgetExceeded` with no findings once exceeded), and
  finalizes through `StreamAnalyzer.Finalize`. The handler answers 422 on
  budget breach, never truncates, and routes any failed store read or canceled
  analysis through `writeIaCReadFailure` (499 on client cancel, never partial
  200 findings).

A request at a bound is served exactly as before. Each rejection tags the
`SpanQueryDeadIaC` span with `eshu.query.dead_iac.rejected_bound`, and a
request that reached the fallback records `eshu.query.dead_iac.content_bytes`.
`dead_bounds_test.go`, `dead_bounds_batch_test.go`,
`dead_bounds_file_limit_test.go`, and `dead_bounds_span_test.go` pin each
bound, batch statement ceiling, and cancellation contract.

Not yet bounded here: no single file's size is bounded before it is loaded.

## AWS collector scope formats

AWS collector scopes arrive in two canonical shapes: 3-part regional scopes
(`aws:<12-digit-account>:<region>`) and 4-part per-service slices
(`aws:<12-digit-account>:<region>:<service>`). Both
`replatformingAWSSelectorScopeIDPattern` (shared by
`handleReplatformingSelectors` and `bindIaCManagementFilterAccess` across all
seven IaC/replatforming management handlers) and the Postgres selector queries
admit both shapes while rejecting malformed trailing-colon grants
(`aws:<account>:<region>:`). `ReplatformingSelectorLabel` formats 4-part
service slices as `<service> in <region> (account ...<last4>)` and 3-part
regional scopes (`Service == ""`) as `<region> (account ...<last4>)` (or
`account unknown`), without claiming `"all services"`.

## Extended resource browse kinds

`GET /api/v0/iac/resources` serves the closed browse kind set (`resource`,
`module`, `data-source`, `state-resource`, and `backend`) through
`InventoryStore.SearchActive`:

- `kind=state-resource` reads active-generation `terraform_state_resource` facts,
  accepting either Terraform state `type` or legacy `resource_type`, normalizing
  qualified Terraform provider strings (`provider["..."]`, `provider.*`, plus
  leading `<provider>_` fallback from `item_type`) to match short provider
  filters, deduplicating `(scope_id, lineage, address)` deterministically, and
  loading every row sharing boundary addresses before `(name, id)` cursor
  filtering so shared-address state scopes do not skip or drop across pages.
- Repository resolution for `state-resource` reads payload `config_repo_id` /
  `repo_id` in Postgres and falls back to bounded graph hydration over
  `:TerraformStateResource.config_repo_id` and incoming
  `(:TerraformResource)-[:MATCHES_STATE]->(:TerraformStateResource)` edges
  (`filterStateResourcesByGraphRepository` / `hydrateMissingStateResourceRepos`);
  when a caller requests `repository` on `state-resource` without inline payload
  ownership keys, Postgres omits the inline `config_repo_id`/`repo_id` filter
  unless graph filtering proves membership; the graph-fallback scan is bounded
  to `25 x 201` (`5,025` candidate rows) and sets `truncated: true` with
  `next_cursor` advancing past the last scanned candidate when the cap is hit,
  and scoped callers always fail closed on ungranted repositories.
- `LookupModuleMetadata` returns a wrapped error if module manifest JSON fails
  to unmarshal rather than returning blank metadata silently.
