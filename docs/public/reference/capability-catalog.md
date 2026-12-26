# Capability Catalog

The capability catalog is one auditable source that answers, per capability, whether Eshu has implemented it, where it is exposed, what proves it, how mature it is, what gaps remain, and which issues track it. <!-- product-claim: id=docs.capability-catalog.auditable-source -->
It reconciles the capability matrix, an editorial overlay, and the live MCP tool
registry into a deterministic artifact.

This is the repo-owned answer to "is this feature missing, or does the
foundation already exist?". It is the comparison point for the competitive-audit
preflight and the docs freshness guard.

## Sources

| Source | File | Provides |
| --- | --- | --- |
| Capability matrix | `specs/capability-matrix.v1.yaml` + `specs/capability-matrix/*.yaml` | capability ids, per-profile support and truth ceilings, declared tools, proof signals, answering stores |
| Editorial overlay | `specs/capability-catalog.v1.yaml` | display names, owner packages, maturity overrides, known gaps, linked issues, docs, exemptions, non-MCP surfaces |
| Authorization catalog | `specs/authorization-catalog.v1.yaml` | built-in roles, data classes, permission families, bootstrap-owner posture, and per-capability grant metadata |
| Live MCP registry | `go/internal/mcp` (`ReadOnlyTools`) | the tool names exposed to MCP clients |
| Surface inventory overlay | `specs/surface-inventory.v1.yaml` | surface readiness lanes plus collector fact-kind provenance contracts |

The matrix and Go contract (`go/internal/query/contract`) remain the source
of truth for runtime behavior. The catalog adds the editorial and reconciliation
layer; it never changes runtime truth. See
[Capability Conformance Spec](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/capability-conformance-spec.md).

## Generated artifact

The reconciled catalog is generated to
`go/internal/capabilitycatalog/data/catalog.generated.json` and embedded for the
API, MCP, and console to read. Each entry carries:

- `capability`, `display_name`, `owner_package`
- `answering_stores` — the store or stores that answer the capability's
  reads: `graph`, `fact_records_reducer`, `fact_records_collector`,
  `read_table:<table>`, `content_search`, `status_fixed`, or `delegated`.
  `delegated` means the capability's own handler reads no Eshu store. It
  calls other capabilities' read-only MCP tools in-process, and the owner of
  each tool declares that read; tools with no capability row yet are tracked
  in a shrink-only list by the store audit. A `delegated` row declares nothing
  else, or the matrix fails to load. A capability with no declared store fails
  `capability-inventory -mode verify`.
- `maturity` (effective) and `derived_maturity`, with `maturity_reason` for
  overrides
- `surfaces` — each declared tool classified as `mcp`, `api`, `logical`, or
  `unknown`
- `authorization` — the matched permission family, action, data classes, scope
  levels, default roles, and sensitive-data marker
- `profiles` — per-profile status, truth ceiling, required runtime, p95 latency
  budget, and max-scope claim
- `proof_signals` — deduplicated verification signals from the matrix
- `known_gaps`, `linked_issues`, `docs`, `console`

The top-level `authorization` block carries the built-in role catalog,
data-class catalog, permission-family rules, bootstrap-owner posture, and custom
policy posture. See [Authorization Catalog](#authorization-catalog).

By default, `GET /api/v0/capabilities` and `get_capability_catalog` return the
**compact** view: each entry omits `profiles` and `proof_signals`, and the
top-level `authorization` block is present but empty. This keeps a default
page small enough for MCP clients (default `limit=12`). Pass `view=full` for
the complete entry shape and `include_authorization=true` for the full
authorization catalog.

## Maturity

Maturity is derived from the matrix support statuses:

| Maturity | Meaning |
| --- | --- |
| `general_availability` | supported in the production profile |
| `experimental` | production profile marks it experimental |
| `preview` | supported in a local profile but not production |
| `not_implemented` | no profile supports it |
| `gated` | overlay-only: exists but withheld from a public surface (for example a pending chart) |
| `degraded` | overlay-only: exposed but operating below contract |

`gated` and `degraded` cannot be derived from the matrix; the overlay assigns
them and each requires a `maturity_reason`.

## Surfaces

The same embedded artifact is exposed through three surfaces, so they report the same catalog state: <!-- product-claim: id=docs.capability-catalog.surface-parity -->

| Surface | Where | Notes |
| --- | --- | --- |
| HTTP API | `GET /api/v0/capabilities` | Bounded read with optional `maturity` and `owner` filters, `limit`/`offset` paging (default `limit=12`, plus `truncated`/`next_offset` in the response), and `view=compact\|full` / `include_authorization` detail toggles; exact truth, fresh freshness. |
| MCP tool | `get_capability_catalog` | Routes to `GET /api/v0/capabilities` with the same filters; prompt-ready. |
| Console | Capabilities page (System nav) | Capability matrix table with maturity, surfaces, proof, owner, and linked issues; truthful empty/unavailable state. |

The API serves the embedded artifact from `capabilitycatalog.Load`; the MCP tool
dispatches to the same route; the console fetches the same endpoint. Parity is
covered by `go/internal/query/capabilities_test.go` (API total equals the
embedded catalog), `go/internal/mcp/tools_runtime_test.go` (tool routes to the
endpoint), and `apps/console/src/pages/CapabilityMatrixPage.test.tsx`.

## Surface Inventory

The companion surface inventory is generated to
`go/internal/capabilitycatalog/data/surface-inventory.generated.json` and exposed
through `GET /api/v0/surface-inventory`, `get_surface_inventory`, and the console
surface inventory page. It enumerates command binaries, collector families,
reducer domains, API routes, MCP tools, and routed console pages from live code.

Collector rows include `collector_contract`, which maps emitted fact kinds to
projection/read surfaces, proof gates, and fixture references. Its
`truth_profile` separates deterministic collector evidence from provider-gated
collectors and optional semantic output, preserving the contract that deterministic
truth remains available without provider keys.

`go run ./cmd/capability-inventory -mode verify` fails with
`collector_fact_kind_unmapped` when a live collector fact kind is missing from
the manifest, so API, MCP, and console provenance cannot drift into a
hand-maintained list.

## Reconciliation findings

`go run ./cmd/capability-inventory -mode verify` fails when the catalog does not
reconcile. Findings include orphan MCP tools (a registered tool with no
capability and no exemption), unmatched surfaces (a declared tool with no MCP
match and no non-MCP-surface declaration), and stale overlay entries. Intentional
gaps are recorded in the overlay with a reason so the gate stays green and the
gap stays auditable.

## Capability Budget Proof

Capability-matrix rows may declare `p95_latency_ms` and `max_scope_size`.
Those budget claims are included in the generated catalog profiles, and the
operator-supplied public proof artifact is checked with:

```bash
cd go
go run ./cmd/capability-inventory \
  -mode budget-proof \
  -budget-artifact ../capability-budget-proof.json
```

The gate fails when a supported row with a latency or max-scope budget has no
measurement, measured p95 exceeds budget without a linked public issue, max
scope lacks limit/truncation proof, API and MCP measurements disagree for a
proxied surface, a pass claim hides retry/dead-letter/truncation failures, or
the artifact contains private-looking data.

## Docs freshness guard

Docs pages that assert capability state must bind the claim to a stable
capability id with a machine-checkable marker. The marker is an HTML comment, so
it is invisible in rendered MkDocs output:

```markdown
<!-- capability-state: id=component_extensions.diagnostics state=ga issue=2700 -->
```

`state` accepts any catalog maturity (`general_availability` or its `ga` alias,
`experimental`, `preview`, `gated`, `degraded`, `not_implemented`). The guard
flags any marker that names an unknown capability, uses an invalid state, or
contradicts the catalog maturity, naming the doc, line, capability, claimed
state, and expected state.

```bash
cd go
go run ./cmd/capability-inventory -mode docs        # fails on contradictions
```

`TestDocsFreshnessAgainstRealDocs` (in `cmd/capability-inventory`) runs this as a
CI gate. The contract is marker-based on purpose: prose is not machine-parsed, so
add a marker beside any capability-state claim you want guarded, and keep the
surrounding prose consistent with it.

## Product claim ledger

Broad public product claims must also be registered in
`specs/product-claims.v1.yaml` when one marker cannot prove the full sentence.
Use the ledger for capability breadth, evidence-continuity promises, API/MCP or
console surface counts, performance or scale statements, no-provider-key
behavior, and parity claims.

Each row binds one exact source line to capability ids, claimed maturity, owner
packages, implementation paths, API/MCP/console surfaces, deterministic evidence,
semantic-output posture, proof command or artifact, catalog proof-signal
references, generated surface-count expectations when prose names a count, and
tracking issue state for partial or gated portions. The source line must carry a
matching `&lt;!-- product-claim: id=<claim-id> --&gt;` marker, and
the ledger quote must match that whole line after whitespace normalization.
Mark deliberately non-contractual prose as
`&lt;!-- product-claim: id=<claim-id> state=unguarded --&gt;` instead of adding a
ledger row.

`capability-inventory -mode docs` fails when a guarded marker has no ledger row,
a ledger row has no guarded marker at its exact source path and line, or a row
names an unknown capability, stale maturity, missing owner/surface/path/proof,
required semantic output, invalid issue state, stale generated surface count, or
moved source line. Each proof signal must match a `proof_signals` entry on the
referenced capability in the generated catalog, so free-form commands cannot be
the only evidence. The deterministic docs gate runs without provider keys or
network access.

### Two gates, one guard, no repeated scan

This same product claim ledger check is the last step of both `-mode docs` and
the narrower `-mode product-claims`, and both call the identical
`checkProductClaims` code path, so they can never disagree on what counts as a
finding:

- **MCP Schema Drift** (`mcp-schema-drift.yml`) runs the full `-mode docs` scan
  — capability-state markers, collector-state markers, and the product claim
  ledger — on every PR, so drift caused by a code change (not just a docs
  change) is always caught.
- **Product Claim Ledger** (`product-claim-ledger.yml`) runs only
  `-mode product-claims` on claim-relevant paths, push, schedule, and manual
  dispatch. It skips the capability-state and collector-state marker scans
  `-mode docs` already ran in the sibling workflow, and adds the one check that
  workflow does not do: live issue-state verification. It sets
  `ESHU_VERIFY_PRODUCT_CLAIM_ISSUES_LIVE=1` and the read-only Actions token on
  every one of its triggering events (pull requests, pushes, the weekly
  schedule, and manual dispatch), with a bounded 30-second timeout.

Before #4073, the product-claim-ledger workflow ran `-mode docs` twice per
invocation (once without live checks, once with), duplicating its own
capability-state/collector-state scan on top of the identical scan
mcp-schema-drift.yml already ran. The narrower mode removes both repeats
without dropping any check: `-mode docs` still runs, still deterministic,
still catches everything it caught before.

## Workflow

```bash
cd go
# Inspect findings and entry count.
go run ./cmd/capability-inventory -mode report
# Regenerate the artifact after a matrix or overlay change.
go run ./cmd/capability-inventory -mode generate
# Drift gate (CI): findings empty and artifact fresh.
go run ./cmd/capability-inventory -mode verify
```

When you add an MCP tool or a matrix capability, run `verify`. If it reports an
orphan tool or unmatched surface, either map it to a capability or record an
exemption (with a reason and, where relevant, a tracking issue) in
`specs/capability-catalog.v1.yaml`, then regenerate.

If it reports a missing authorization grant, add or adjust a permission-family
prefix in `specs/authorization-catalog.v1.yaml`. Runtime enforcement still
belongs in the API/MCP/Ask/search implementation slices, but every capability
must have cataloged role, action, scope, and data-class metadata before it ships
as part of the v1 user-management model.

## Supply-chain impact reads

The three impact capabilities still read from mixed stores — none is
winners-only. Measured at `origin/main` `8b7156f110` from
`catalog.generated.json`: `supply_chain.impact_findings.list` answers from
`read_table:supply_chain_impact_finding_supports`,
`read_table:supply_chain_impact_canonical_winners`, `fact_records_reducer`,
and `fact_records_collector` (plus readiness tables);
`supply_chain.impact_findings.aggregate` answers from the supports table, the
winners table, and `fact_records_reducer`;
`supply_chain.impact_explanation.read` answers from the supports table,
`fact_records_reducer`, and `fact_records_collector` (plus readiness tables).
Store-honesty enforcement is partial: the layer-2 audit is live (#11251),
the waiver burn-down is still open (#11212), and graph/content reads are not
recorded — so this catalog does not claim every capability is fully
enforced (background measurements are tracked on #10880).

## Authorization Catalog

The authorization catalog is Eshu's v1 role, grant, and data-class inventory,
source-controlled at `specs/authorization-catalog.v1.yaml` and embedded into
`go/internal/capabilitycatalog/data/catalog.generated.json`. It defines `roles`,
`data_classes` (closed sensitivity names), `permission_families` (capability-id
prefixes mapped to action, data classes, scope levels, and default roles),
`bootstrap_owner` (admin + sensitive-data grants, delegable after setup), and
`custom_policy` (v1 extensible posture).

### Built-In Roles

| Role | Intended use |
| --- | --- |
| `tenant_admin` | Manages users, memberships, provider settings, roles, grants, tokens, and workspace settings. Does **not** include sensitive-data grants by default. |
| `developer` | Reads granted repository, source, code graph, documentation, service context, Ask/search, and citation evidence. |
| `operator` | Reads runtime status, freshness, collector posture, service context, and recovery diagnostics. |
| `security_analyst` | Reads sensitive cloud/IaC, secrets/IAM, supply-chain, audit, and security evidence. |
| `auditor` | Reads audit, export, governance, admission, work-item, and status evidence without write power. |
| `sensitive_data_reader` | Delegated sensitive-data visibility without broad tenant administration. |
| `owner` | Bootstrap-capable owner with admin plus sensitive-data grants (delegable or removable after setup). |

Sensitive-data visibility is separate from tenant administration: granting
`tenant_admin` never grants `sensitive_data_reader` or `owner`.

### Permission Families

| Family | Example mapped capabilities |
| --- | --- |
| `identity_admin` | Local/OIDC/SAML user, membership, provider, MFA, and workspace admin surfaces. |
| `roles_grants` | Capability catalog and effective-permission/grant inspection. |
| `tokens` | Personal-token and service-principal token lifecycle. |
| `repository_content` | Code search, content, graph, code quality, call graph, evidence citation, and dependency reads. |
| `service_runtime` | Service/workload context, deployment stories, incidents, runtime topology, Kubernetes, and observability coverage. |
| `cloud_iac` | IaC quality, cloud inventory, drift, import, unmanaged resources, and replatforming. |
| `secrets_iam` | Secrets/IAM trust-chain, privilege posture, access paths, and posture gaps. |
| `supply_chain` | Package, SBOM, image, vulnerability, reachability, security-alert, and CI/CD correlations. |
| `docs_semantic` | Documentation facts/findings and semantic evidence/status. |
| `ask_search` | Ask Eshu, semantic search, citations, reasoning, and narration posture. |
| `operations_status` | Freshness, governance, collector readiness, surface inventory, schema, metrics, and query workflow catalogs. |
| `audit_export` | Admission decisions, work-item evidence, audit/export, and denied-decision inspection. |
| `admin_recovery` | Component extension, recovery, backfill, replay, dead-letter, bootstrap, and break-glass administration. |

Families with live capability prefixes must match at least one capability row;
planned families may exist without live rows. Real-spec tests
(`go test ./internal/capabilitycatalog ./cmd/capability-inventory -count=1`)
fail if any capability lacks authorization metadata, references an unknown data
class, drops bootstrap-owner grants, or grants `tenant_admin` sensitive-data
visibility by default.

## Related

- [Capability Conformance Spec](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/capability-conformance-spec.md)
- [MCP Tool Contract Matrix](mcp-tool-contract-matrix.md)
- [Hosted Governance Posture](../operate/hosted-governance.md)
- [First-Run Setup and SSO](../operate/first-run-setup-and-sso.md)
- `specs/README.md`
- `go/internal/capabilitycatalog/README.md`
