# Tier-3 reducer pilot: IAM role-chain closure (#13758)

Status: **Shipped as a pilot.** The pilot is an example in this repository,
not a supported plugin, and core does not install or run it in production.
It exists to prove the Tier-3 reducer path of ADR-007 end to end: a
standalone binary built against the published `eshu-sdk/reducer` v0.1.0 and
run out of process by `go/internal/reducer/extensionhost`.

Refs #13758. Stacked on #13757 (the reducer extension host).

## What the pilot computes

AWS trust policies say which principal may assume which role. The bundled
Tier-2 pack `iam_can_assume` already turns each trust statement into one
`CAN_ASSUME` edge: `principal -[:CAN_ASSUME]-> role`. That answers "who can
assume this role directly".

The question a security reviewer asks next is "who can reach this role at
all": user `u` assumes role `r1`, which may assume `r2`, which may assume
`admin`. The pilot computes that transitive closure. For every ordered pair
whose shortest chain of trust is two or more hops, it proposes one
`CAN_ASSUME` edge with `mechanism: role_chain`, the hop count, and the
intermediate roles.

```mermaid
flowchart LR
  u[user u] -- pack: 1 hop --> r1[role r1]
  r1 -- pack: 1 hop --> r2[role r2]
  r2 -- pack: 1 hop --> admin[role admin]
  u -. pilot: 3 hops, via r1,r2 .-> admin
  u -. pilot: 2 hops, via r1 .-> r2
  r1 -. pilot: 2 hops, via r2 .-> admin
```

## Why Tier-2 cannot express it

`correlation-pack/v1` (eshu-sdk/rulepack v0.2.0) evaluates fixed-shape
joins over input facts. Four properties of its rule set rule out a closure:

| Pack property (source) | Consequence |
| --- | --- |
| A `match` rule's `left` must be an `extract_key` rule over input facts (enforced by the `eshu-sdk/rulepack` validator). Inputs are fact kinds, never pack outputs. | No rule can read an edge another rule derived, so the pack cannot iterate to a fixpoint. |
| A match has at most 32 joins, each resolving one key (`HardMaxFanIn`). | A pack could spell out "exactly k hops" for small fixed k, but not "any number of hops". |
| `max_matches` is at most 16 per join, and `abstain_ambiguous` abstains past it (`HardMaxMatches`). | Unrolled joins over a role graph with fan-out abstain instead of answering. |
| No rule kind expresses "there is no shorter path" or "this pair was reached last generation but not now". | Shortest-path selection and closure retraction need negation over all paths and a diff across generations. |

The pilot needs breadth-first search with a visited set (cycles are common:
roles that trust each other), a shortest-path choice, a hop bound, and
retraction of pairs whose chain broke. That is ordinary code, which is what
Tier-3 is for.

## Contract

| Field | Value |
| --- | --- |
| Producer id | `dev.eshu.pilot.iam-role-chain` |
| Claim domain | `iam_role_chain_closure`. It must not be a built-in domain: the host refuses any claim domain `contractdomain.ParseDomain` accepts. |
| Protocol | `reducer-sdk/v1alpha1`, adapter `oci` in the manifest, `process` in tests |
| Input facts | `aws_iam_permission` 1.0.0, `aws_resource` 1.0.0, same scope |
| Emits | Core edge `CAN_ASSUME` between core `CloudResource {uid}` nodes. No nodes, no findings. |
| Edge properties | `mechanism` (`role_chain`), `hop_count`, `via` (intermediate uids), `source_principal_kind` (`role` or `user`) |
| Truth | Confidence 0.9, so the host stamps `derived`. Provenance basis `derived`. |
| Quotas | 100000 facts, 50000 intents, 65536 bytes per intent |
| Metrics prefix | `eshu_dp_iam_role_chain_` |

### Grants

The pilot needs two `ReducerGrant` rows, both bound to its producer id,
version, the claim domain, and scope kind `account`:

| Surface | Name | Why |
| --- | --- | --- |
| `label` | `CloudResource` | Edge endpoints are core nodes core already wrote. |
| `edge_type` | `CAN_ASSUME` | The edge type is core-owned. |

`examples/reducers/iam-role-chain/grant.example.json` holds both rows in the
registry's JSON shape. Granting a core edge type has a condition, covered
next.

## Sharing CAN_ASSUME with the pack

The pilot writes the same relationship type as the bundled pack. Before this
change both the pack and the host wrote `MERGE (a)-[rel:CAN_ASSUME]->(b)`
with no relationship key, so two writers on one pair would land on one
relationship. With `PreserveForeignOwner`, whichever wrote second silently
skipped its write, and a retract by either could remove the pair's only
edge.

A new edge type (`CAN_ASSUME_TRANSITIVELY`) was the first ruling. It was
not possible: edge types are registered in the SDK
(`edgetype.IsRegistered` delegates to eshu-sdk), the pinned
`runtimecontract` v0.6.1 is the latest release, and cutting a release is an
irreversible external publish outside this change. The binding ruling was
to key both writers:

- The host stamps every plugin core-edge upsert with
  `writer_key = reducer/plugin/<producer id>`, MERGEs on it
  (`RelationshipIdentityKeys: [writer_key]`), and refuses a plugin-supplied
  `writer_key` with `ErrAdmission`. The `reducer/plugin/` prefix matters:
  producer ids may contain underscores, so a bare producer id could equal a
  pack's key.
- The pack sets `writer_key: {literal: iam_can_assume}` and
  `edge_identity_keys: [writer_key]`.
- The materialized-edge family registry, the Ifá resolver, and the Ifá
  expected-edge fixture carry the keyed identity.
- `CAN_ASSUME` may be granted to a plugin only while every core writer of
  it is keyed. `pilot/writers_test.go` enforces that with a census of every
  Go string literal naming `CAN_ASSUME` and every bundled pack output that
  writes it.

Rejected: ordering the two writers so they never overlap. It serializes
work to hide a collision and breaks under retries.

Upgrade: graphs written before this change hold unkeyed pack edges. Packs
declaring `edge_identity_keys` never skip the prior-output retract in
`rulepack/handler.go` (even on first-generation attempt 1), and the pack's
scope retract adopts edges without `rule_pack`, so both prior-generation runs
and first-generation upgrades replace legacy unkeyed edges with one keyed edge
per pair. The live Neo4j test proves both `prior_generation` and
`first_generation_attempt_1` across the with-`rule_pack` and
without-`rule_pack` cases.

## Rules the pilot follows

- One-hop admission is the pack's, exactly: `policy_source = trust`,
  `effect = Allow`, each assume principal trimmed and matching
  `^arn:[^*]+$`, the principal resolved by ARN or resource id to a scanned
  role or user, the target a scanned role, no self-loop. An ARN two distinct
  uids claim is ambiguous and abstains. Uids use
  `coalesce(resource_id, arn)`, as the pack and core do.
- Emit only pairs whose shortest live chain is two or more hops. One-hop
  pairs belong to the pack.
- `via` is the intermediate uids of one shortest chain, chosen by walking
  sources and successors in sorted order, so output is independent of fact
  order.
- Fail closed, never truncate: a chain longer than 8 hops or an intent count
  over the claim quota refuses the whole claim with a `failure` status, a
  terminal state, zero intents, and
  `eshu_dp_iam_role_chain_fail_closed_total{reason}`. The quota is checked
  inside the walk, so an oversized claim stops before it allocates every
  pair.
- Retract = every pair the full fact set (tombstones included) reaches at
  any hop, minus the pairs emitted. That withdraws a chain that broke, and a
  chain that shrank to one hop.

## Proof

| Proof | Where | Result |
| --- | --- | --- |
| SDK conformance (manifest, guard, permutation determinism, re-emission) | pilot `conformance_test.go` | Pass; two broken-reducer negative controls fail as intended |
| Import boundary: no `eshu/go/internal` import, no `replace`, SDK v0.1.0 pinned | pilot `boundary_test.go` | Pass |
| Uid parity with `payload.CloudResourceUID` | `pilot/e2e_test.go` | Equal |
| Graph after gen-1 and gen-2 equals the golden digests, through `ProcessRunner` | `pilot/e2e_test.go` | Equal |
| Chains equal an independent BFS over the pack's own one-hop edges; every `via` is a pack path | `pilot/pack_parity_test.go` | Equal |
| Pack and plugin relationships coexist on one pair, both run orders, each retract removes only its own | `pilot/coexist_test.go`, live test | Pass; red when the host's `RelationshipIdentityKeys` is removed, and red on live Neo4j when the pack's `edge_identity_keys` is removed |
| Eight (memory) and four (Neo4j) concurrent retries converge | `pilot/e2e_test.go`, live test | Pass under `-race` |
| Missing grant refuses activation; domain or scope mismatch refuses the claim | `pilot/e2e_test.go` | `ErrGrantDenied`, empty graph |
| Digest-pinned OCI run with the sandbox flags, no leftovers | `pilot/oci_test.go` | Pass |
| Legacy unkeyed pack edges upgrade to one keyed edge | live test | Pass |

### Parity numbers

The corpus (`examples/reducers/iam-role-chain/testdata/corpus.json`) has
134 facts: 10 users and 6 layers of 10 roles, each role trusting two
principals in the layer before, skip edges two layers down, same-layer
2-cycles, and noise the pack ignores (Deny, inline, a service principal, a
wildcard). Gen-2 tombstones every eleventh trust fact and two role
resources.

| Set | Count | SHA-256 of sorted canonical lines |
| --- | --- | --- |
| Gen-1 chains | 1331 | `727554bcc62cb3f8e1e8c8142c04af703096966205d780515e2dfc35356781cc` |
| Gen-2 chains | 1036 | `94841eacc01558bc2ff6b6edfd1de0f3088691f0eb0d46f6327bad84cf1fd4db` |
| Gen-2 retracts | 455 | `10936b5f743cc633d21f8b4a5be81efc5a199d90d4954de3795229942d422e23` |

Each digest was reproduced from the graph, not from plugin output, in three
places: the in-memory writer model through `ProcessRunner`, the same model
through `OCIRunner`, and Neo4j 5.26 through the real generic writers. The
pack wrote 160 one-hop edges in gen-1 and 136 in gen-2. The plugin
committed 1491 intents in each generation (gen-1: 1331 upserts plus 160
one-hop retracts; gen-2: 1036 plus 455).

### Overhead

Same claim (gen-2, 134 facts, 1491 intents), discard writers, 30 runs per
sample, 6 samples, medians. Apple M5 Max, 18 cores, darwin, Go 1.26.12,
load average 3.8 to 4.8. Measured by `BenchmarkHostProcessRunner` and
`BenchmarkHostInProcessReplay` in
`go/internal/reducer/extensionhost/pilot/bench_test.go`, with a prebuilt
pilot binary and `-benchtime=30x -count=6 -benchmem`, and by the pilot
module's `BenchmarkReduce` with `-count=6 -benchmem`.

| Measurement | Wall time per claim | Host allocation per claim |
| --- | --- | --- |
| `host.Run` with `ProcessRunner` (real binary) | 459.6 ms | 57.9 MB, 1.05 M allocs |
| `host.Run` fed the captured stdout in process | 306.3 ms | 52.9 MB, 1.05 M allocs |
| Difference: the process boundary and plugin-side work | 153.3 ms (+50%) | +5.0 MB |
| Pilot `Reduce` alone, in process (pilot `BenchmarkReduce`) | 1.96 ms | 4.3 MB, 29.6 k allocs |
| Child peak RSS (`getrusage` `RUSAGE_CHILDREN`, bytes on darwin) | 16.7 MiB | |

Commands: `pilot/README.md` and the pilot module's README.

Where the time goes, from a CPU profile of the in-process replay: 82% of
host time is in `stream.Read`, and 78% is in `reducer.EdgeIntent.Validate`
calling the SDK's content-safety scan (`scanValue`, a raw-query and
sensitive-value regex over every string value). The scan runs twice per
intent on the host, once in `stream.Frame.Validate` and once in
`Guard.Admit`. The SDK emitter in the plugin runs the same two checks
(`emitter.go`), so most of the 153.3 ms boundary difference is inferred to
be the plugin repeating that scan rather than process start-up. That split
is inferred from the profile and the SDK source; process start-up alone was
not measured.

So at this size the per-intent content-safety scan dominates, not the
algorithm and not the process boundary. Cutting the repeated scan is an SDK
change, outside this pilot.

## Operator signals

- Host: `eshu_dp_reducer_extension_*` metrics, the `reducer.extension.run`
  span, grant decisions, and replayed plugin counters (see the extension
  host README).
- Plugin: `eshu_dp_iam_role_chain_chains_total{op}` (upsert, retract) and
  `eshu_dp_iam_role_chain_fail_closed_total{reason}` (`hop_bound_exceeded`,
  `intent_quota_exceeded`), replayed through the host.

## Decision Gate 3 and the Phase 2 inventory

This change records ADR-007 Decision Gate 3 as passed in
`docs/public/decisions/index.md`. The gate's four items (protocol,
intent validation, replay and idempotency, trust and sandbox) map to the host
from #13757 and the proofs above. The GA unlock list in
`reducer-sdk-v1alpha1-spec.md` stays open.

| Phase 2 item | Source | Checked here |
| --- | --- | --- |
| 13 bundled Tier-2 packs: 11 AWS, 2 code-metadata | #13759, #13761 | Yes: `go/internal/correlation/pack/bundled/` holds 11 `aws/` and 2 `code/` packs |
| `hashicorp/hcl/v2` removed from core | #13762 | Yes: absent from `go/go.mod` |
| `eshu-hq/eshu-registry` stood up | #13763 | Commit history only |
| 5 Terraform state, cloud ownership, Crossplane, and Kubernetes domains stay Tier 1 | #13760 | Yes: the issue's binding scope decision (production I/O, state, or truth-ceiling contracts outside Tier 2) |
| 3 AWS domains stay Tier 1 (`aws_cloud_image`, `ec2_internet_exposure`, `ssm_host_inventory`) | #13759 | Yes: the issue's binding scope update |
| 12 code, documentation, and repository metadata, observability, incident, and SBOM domains stay Tier 1 | #13761 | Yes: PR #13839's body cites the binding tier audit (Postgres or graph reads, advisory locks, fencing, or read-model writes) |

## Not in this change

- Core does not install or schedule reducer plugins. `componentType:
  reducer` is not installable through `Registry.Install`, and no reducer
  claim is ever produced for `iam_role_chain_closure`. Running the pilot in
  a deployment needs an install path and a claim producer.
- No image signing or provenance verification. The manifest artifact digest
  is a placeholder. The OCI proof uses a local registry digest.
- Namespaced plugin nodes, edges, and findings are still admitted, counted,
  and not written.
- Externally loaded Tier-2 packs (`LoadExternal`) are outside the
  `CAN_ASSUME` writer census. An operator who grants one `CAN_ASSUME` must
  key it on `writer_key` too.

NOT_CHECKED: the benchmark on Linux and on CI runners; process start-up cost
on its own; the pilot on NornicDB (not a supported deployment backend).
