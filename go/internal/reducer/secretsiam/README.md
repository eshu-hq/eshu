# secretsiam

Resolves who can reach which secret, and how, by joining AWS IAM, Kubernetes,
GCP workload-identity and Vault source facts into reducer-owned read models,
then projecting the exact ones into the canonical graph.

This package moved out of the flat `internal/reducer` root.
It is a domain family: it owns two reducer domains and the pipeline behind
them, and nothing else in the reducer depends on its internals.

## What it owns

| piece | file | what it does |
|---|---|---|
| `SecretsIAMTrustChainHandler` | `secrets_iam_trust_chain.go` | the reducer handler for `secrets_iam_trust_chain` |
| `BuildSecretsIAMTrustChainReadModels` | `secrets_iam_trust_chain_build.go` | joins the evidence packet into the four read models |
| identity resolution | `secrets_iam_trust_chain_resolve.go` | matches service accounts to IAM roles, Vault roles and GCP identities, including the direct no-Vault AWS chain |
| direct AWS outcomes | `secrets_iam_direct_aws.go` | counts direct (no-Vault) AWS chains and principal/trust gaps for the handler counter, span and completion log |
| Vault Kubernetes chain | `secrets_iam_trust_chain_vault_k8s.go` | emits a `vault_k8s_identity_trust_chain` for each (workload, Vault auth role) pair that no AWS chain already covers, when the role binds the ServiceAccount join key exactly |
| Vault ACL matching | `secrets_iam_vault_paths.go`, `secrets_iam_vault_policy_match.go` | resolves a role's token policies to secret access paths with Vault `+` and trailing `*` glob matching, and Vault's cross-policy precedence (highest-priority path wins, one path unions its capabilities) |
| Vault cloud bridge | `secrets_iam_vault_cloud_bridge.go` | resolves a Vault AWS or GCP auth role to the one `CloudResource` principal it binds exactly |
| observation builders | `secrets_iam_trust_chain_observations.go` | turns resolved state into posture observations and gaps |
| IAM role identity | `secrets_iam_trust_chain_iam_role.go` | derives the AWS IAM role `CloudResource` uid the graph joins on |
| GCP workload identity | `secrets_iam_trust_chain_gcp.go` | the GCP service-account and binding lane |
| external trust posture | `secrets_iam_external_trust.go` | flags `sts:AssumeRole` trust without `sts:ExternalId` |
| `TrustChainDomainDefinition` | `secrets_iam_trust_chain_domain.go` | the additive domain definition the root registers |
| `PostgresSecretsIAMTrustChainWriter` | `secrets_iam_trust_chain_writer.go` | persists the four derived fact kinds plus `reducer_secrets_iam_vault_cloud_bridge` |
| `SecretsIAMGraphProjectionHandler` | `secrets_iam_graph_projection.go` | the reducer handler for `secrets_iam_graph_projection` |
| `ExtractSecretsIAMGraphRows` | `secrets_iam_graph_projection_extract.go` | turns exact read models into node and edge rows |
| Vault cloud bridge rows | `secrets_iam_graph_projection_bridge.go` | turns a bridge fact into the `VaultAuthRole` node, its policy nodes and edges, and the `CloudResource` authenticates edge |
| endpoint readiness gate | `secrets_iam_graph_projection_readiness.go` | defers the write until cross-scope endpoints commit |

## Exported surface

| symbol | what it is |
|---|---|
| `SecretsIAMTrustChainState` + 6 state constants | how completely one chain resolved |
| `SecretsIAMTrustChainReadModels` | the four read models one intent produces, plus the Vault cloud bridges |
| `SecretsIAMIdentityTrustChain` | one resolved workload-to-identity chain |
| `SecretsIAMPrivilegePostureObservation` | one privilege-posture finding |
| `SecretsIAMSecretAccessPath` | one resolved identity-to-secret path; carries `MatchBasis` and `AccessSegment` for Vault paths |
| `SecretsIAMVaultCloudBridge` | one Vault AWS or GCP auth role bound exactly to one `CloudResource` principal |
| `GCPServiceAccountEmailDigest` | the redaction-safe digest a Vault GCP role's bound email joins on |
| `SecretsIAMPostureGap` | why a chain or path could not be completed |
| `SecretsIAMTrustChainLoadStats` | what the bounded evidence load actually read |
| `SecretsIAMTrustChainEvidenceLoader` | loads the bounded source-fact packet |
| `SecretsIAMTrustChainWrite` / `WriteResult` / `Writer` | the durable publication contract |
| `PostgresSecretsIAMTrustChainWriter` | the Postgres implementation of that writer |
| `SecretsIAMTrustChainHandler` | the trust-chain reducer handler |
| `BuildSecretsIAMTrustChainReadModels` | the pure read-model builder |
| `SecretsIAMTrustChainBuildFactKinds` | the fact kinds that builder consumes; the expansion loader derives its cross-scope kind list from it |
| `TrustChainDomainDefinition` | the trust-chain additive domain definition |
| `SecretsIAMGraphWriter` | the four node and six edge write methods, plus scope retract |
| `SecretsIAMGraphProjectionHandler` | the graph projection reducer handler |
| `GraphProjectionDomainDefinition` | the projection additive domain definition |
| `ExtractSecretsIAMGraphRows` | the pure extractor from facts to graph rows |
| `SecretsIAMGraphRows` / `SecretsIAMGraphTally` | the extracted rows and what was skipped |
| `SecretsIAMGraphEvidenceSource` | the evidence source stamped on projected rows |
| `SecretsIAMEndpointNotReadyFailureClass` | the retryable failure class the readiness gate returns |

## Partial is a first-class answer

`SecretsIAMTrustChainState` has six values, not two. A chain that resolved only
halfway is `partial`, one whose evidence is a generation behind is `stale`, one
the collector could not read is `permission_hidden`, and one whose identity
layer this family does not model is `unsupported`. Collapsing any of them into
`unresolved` would report a missing answer where the honest answer is "the
evidence says something, but not enough."

Only `exact` rows are projected into the graph. Everything else stays a read
model with a `SecretsIAMPostureGap` naming what was missing, which is what lets
an operator tell "no such path exists" apart from "we could not see far enough
to tell."

## Vault chains and the cloud bridge

A Vault Kubernetes auth role that binds a ServiceAccount join key exactly
(no wildcard) gives that ServiceAccount's workloads a
`vault_k8s_identity_trust_chain`, with no AWS trust needed. The projection
turns it into `SECRETS_IAM_USES_SERVICE_ACCOUNT` and
`SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE` edges. An exact AWS
chain to the same Vault role wins, so a workload never gets two chains to one
role.

A Vault AWS or GCP auth role that binds one principal exactly becomes a
`SecretsIAMVaultCloudBridge`, persisted as `reducer_secrets_iam_vault_cloud_bridge`
and projected as `CloudResource -[SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->
VaultAuthRole`. A wildcard binding, an uncollected principal, or a principal
that resolves to more than one `CloudResource` yields a posture gap, never an
edge. GCP Workload Identity chains also write `SECRETS_IAM_ASSUMES_IAM_ROLE` edges
with `assume_mode=workload_identity` to the GCP service account `CloudResource`.

Secret access paths match ACL rules to KV entries by plaintext path when both
sides carry one (`match_basis=plaintext_glob`), and by fingerprint otherwise
(`fingerprint_exact`). A plaintext rule is globbed against the full KV v2
request path (`<child namespace>/<mount>/data|metadata/<path>`), so `+` or `*`
may cover the mount or the endpoint segment. A policy reaches KV entries in its
own namespace and its child namespaces on the same cluster. Rules combine
across all of the role's policies the way Vault compiles one ACL: the
highest-priority rule path wins, and one path held by several policies unions
their capabilities. If that winning union holds `deny`, the role gets a
`vault_policy_denied` gap and no path. A winning rule that governs only the KV
v2 `metadata` endpoint never projects `SECRETS_IAM_GRANTS_SECRET_READ`; it counts
as the skip reason `metadata_access_segment`.

## Direct AWS chains (no Vault)

A ServiceAccount does not need a Vault hop for its AWS identity to be
recorded. When no exact Vault Kubernetes auth role binds it, an EKS IRSA
annotation or Pod Identity association plus the matching
`aws_iam_principal` fact and an exact IAM trust — a non-wildcard `Allow`
for its precise web-identity subject, or the `pods.eks.amazonaws.com`
service principal for Pod Identity — emit one exact direct chain per
(workload, role), with empty Vault join keys and no secret access paths.
The projection writes only `SECRETS_IAM_USES_SERVICE_ACCOUNT` and
`SECRETS_IAM_ASSUMES_IAM_ROLE` (to the IAM role's `CloudResource`), and no
Vault nodes or edges: the chain says who the workload runs as in AWS, not
which secrets it can read. A missing principal stays an unresolved
`missing_iam_principal` gap and a non-exact trust a partial
`missing_exact_iam_trust` gap, the same as on the Vault path. A wildcard
Vault selector therefore still admits no Vault hop, but it no longer hides
the exact AWS hop either. A service account with an exact Vault role
never gets a second direct chain to the same role, and its chain identity
is unchanged. GCP Workload Identity accounts stay on the GCP lane alone.

## Two gates keep the graph honest

**Registration.** The reducer root registers the projection domain only when
both a fact loader and a non-nil `SecretsIAMGraphWriter` are wired, so live
graph writes stay off until a deployment opts in (ADR §14). The root's
`secrets_iam_graph_projection_wiring_test.go` proves both directions of that
gate; it lives at the root because it exercises root registration, not this
package.

**Cross-scope endpoint presence.** Before writing, the handler asks
`gpphase.EndpointPresenceLookup` whether every `KubernetesWorkload` and
`CloudResource` uid its edges reference (including the bridge edges' source
`CloudResource`) is already committed. If any is missing
it returns a retryable error classified `SecretsIAMEndpointNotReadyFailureClass`
so the queue re-runs the intent once those endpoints commit, instead of
committing a projection whose edges were silently dropped. A nil
lookup disables the gate.

## Package boundary

Imports point strictly downward. This package reaches `reducer/contract`,
`reducer/factdecode`, `reducer/factload`, `reducer/factwrite`,
`reducer/gpphase`, `reducer/payloadcore`, `reducer/schemadecode`,
`internal/clock` (the trust-chain handler's optional `Clock` for phase
durations; nil falls back to the system clock), `internal/facts`,
`internal/graph/edgetype`, `internal/telemetry`,
`internal/truth` and the factschema SDK, and it never imports the parent
`internal/reducer` package. The dependency runs the other way: the root keeps
compatibility aliases in the secrets stanza of `compat_projection.go` so its own callers, plus
`cmd/reducer`, `internal/storage/postgres` and `internal/replay/costcounting`,
compile unchanged.

Three symbols the root used to own moved down to a shared tier so both sides can
name them:

- `payloadcore.CloudResourceUID` — the canonical `CloudResource` node identity.
  The AWS and Azure resource materializers and this family's IAM-role resolver
  must all produce the same uid, or the `SECRETS_IAM_ASSUMES_IAM_ROLE` edge
  points at a node nothing else writes.
- `factwrite.SingleInsertQuery` — the shared single-row fact upsert this
  family's writer issues.
- `gpphase.EndpointPresenceLookup` — the read half of the endpoint-presence
  primitive. The write half (`EndpointPresenceRow`, `EndpointPresenceWriter`)
  stays at the root with the materializers that publish presence.

## Telemetry

| handler | instrument | labels |
|---|---|---|
| trust chain | `eshu_dp_secrets_iam_reducer_trust_chains_total` | `result`, `confidence` |
| trust chain | `eshu_dp_secrets_iam_posture_observations_total` | `risk_type`, `severity` |
| trust chain | `eshu_dp_secrets_iam_aws_identity_outcomes_total` | `outcome` (`direct_exact`, `missing_iam_principal`, `missing_exact_iam_trust`) |
| graph projection | `eshu_dp_secrets_iam_graph_nodes_written_total` | `node_type` |
| graph projection | `eshu_dp_secrets_iam_graph_edges_written_total` | `edge_type` |
| graph projection | `eshu_dp_secrets_iam_graph_skipped_total` | `skip_reason` |

The graph projection handler also wraps its work, when a Tracer is set,
in the `reducer.secrets_iam_graph_projection` span. The trust-chain
handler likewise wraps its work in the `reducer.secrets_iam_trust_chain`
span when a Tracer is set (production wires one), with one
duration event per phase (load, build, write, vault_inventory,
follow-up) and the
seed/loaded fact counts plus expansion pass count as attributes; its
completion log (`secrets/IAM trust-chain completed`, INFO) carries the
same phase seconds plus `graph_projection_followup_enqueued` (`true`
when `GraphProjectionFollowUp` enqueued a `secrets_iam_graph_projection`
follow-up, `false` when graph projection follow-up is nil/disabled), and
its failure log (`secrets/IAM trust-chain failed`, WARN) carries
`failed_phase` plus the phase seconds measured so far, so a slow or
failed generation names the slow phase even without traces. The `vault_inventory` phase
 runs the optional `VaultInventoryProjector`
(`go/internal/reducer/vault/inventory`), which writes
`vault_inventory_current` after the trust-chain write commits and before
the graph follow-up; its error fails the intent with
`failed_phase=vault_inventory`, and a `vault_inventory` or `follow_up`
failure log carries the measured `vault_inventory_seconds`. Facts rejected for a malformed payload
increment the shared `eshu_dp_reducer_input_invalid_facts_total`
counter, and the reducer executions running either handler stay covered
by `eshu_dp_reducer_executions_total` and
`eshu_dp_reducer_run_duration_seconds`.

At 3 AM, read the skipped counter before the written ones. A projection that
writes nothing because everything was skipped and a projection that writes
nothing because there was nothing to do look identical in the written counters
alone; `skip_reason` is what separates them.

## Gotchas / invariants

- **Do not import the reducer root from here.** If this package needs a symbol
  the root defines, the symbol is in the wrong place: hoist it to a shared-core
  tier (`payloadcore` for generic helpers and identity, `contract` for
  vocabulary, `gpphase` for readiness shapes) and leave a root forwarder,
  rather than reaching upward.
- **`SecretsIAMEndpointNotReadyFailureClass` is a storage contract, not a Go
  identifier.** `internal/storage/postgres`' readiness claim gate matches the
  literal `secrets_iam_endpoint_not_ready` when it decides to re-enqueue rather
  than dead-letter. Changing the string without changing that query turns every
  deferral into a retry-budget burn.
- **The IAM-role uid must match the AWS materializer's.** It is
  `payloadcore.CloudResourceUID(account_id, region, "aws_iam_role", role_arn)`,
  a hash, not a readable ARN. Any drift between this family and the AWS
  resource materializer produces an edge to a node that never gets written, and
  nothing fails loudly.
- **A nil `PresenceLookup` is not "ready", it is "ungated".** The projection
  then writes whatever resolved, and the writer no-ops edges to uncommitted
  endpoints. That is a deliberate opt-out, not a default to rely on.
- **Blank join keys are rejected, not defaulted.** A whitespace-only service
  account join key, a missing Vault role join key or a missing GCP email digest
  quarantines that fact through `factdecode` rather than producing a chain
  keyed on the empty string, which would join everything to everything.

## Related docs

- [Reducer package](../README.md)
- [Secrets/IAM posture collector contract](../../../../docs/public/reference/secrets-iam-posture-collector-contract.md)
- [Telemetry coverage](../../../../docs/internal/observability/telemetry-coverage.md)
