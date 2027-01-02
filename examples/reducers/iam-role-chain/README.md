# IAM role-chain closure (Tier-3 reducer pilot)

An out-of-process Eshu reducer plugin over `reducer-sdk/v1alpha1`. It finds
every IAM role a principal can reach by chaining `sts:AssumeRole` through two
or more trust hops, and proposes a `CAN_ASSUME` edge for each chain. The
extension host in Eshu core validates the output and performs every graph
write; the plugin never sees Postgres or Neo4j.

This directory is a standalone Go module. It imports only
`github.com/eshu-hq/eshu-sdk/reducer` (v0.1.0),
`github.com/eshu-hq/eshu-sdk/runtimecontract` (v0.6.1), the standard library,
and `gopkg.in/yaml.v3` in tests. It has no `replace` directive and no Eshu
internal import; `boundary_test.go` enforces both.

## Why this is a Tier-3 reducer

The bundled Tier-2 pack `iam_can_assume.yaml` reads the same facts and writes
one hop: "principal P may assume role R". Role chaining is the transitive
closure of that relation. It needs a graph walk with a visited set, a hop
bound, and shortest-path bookkeeping. `correlation-pack/v1` rules are bounded
joins and rollups with no recursion, so they cannot express it. The design
note is `docs/internal/design/13758-tier3-reducer-pilot.md` in the Eshu
repository.

## Contract

| | |
| --- | --- |
| Producer id | `dev.eshu.pilot.iam-role-chain` |
| Claim domain | `iam_role_chain_closure` (not a built-in domain) |
| Scope kind | `account` |
| Input facts | `aws_iam_permission` 1.0.0 (trust statements), `aws_resource` 1.0.0 (IAM roles and users) |
| Output | `CAN_ASSUME` between `CloudResource {uid}` nodes |
| Edge properties | `mechanism: role_chain`, `hop_count`, `via` (intermediate role uids), `source_principal_kind` |
| Grants | `label CloudResource` and `edge_type CAN_ASSUME` (`grant.example.json`) |

Rules:

- One-hop admission matches the pack exactly: `policy_source` `trust`, effect
  `Allow`, an assume principal that is a full ARN with no `*`, a scanned role
  or user as the source, a scanned role as the target, no self loop.
- A pair is upserted only when its shortest live chain is two or more hops.
  One-hop pairs belong to the pack.
- A pair that the full fact set (tombstones included) reaches at any hop, but
  that the plugin does not upsert, is retracted. That removes chains a
  tombstone broke and chains that shrank to one hop.
- An ARN two different scanned principals claim is ambiguous and resolves to
  nothing, so the output never depends on fact order.
- A chain longer than 8 hops, or more pairs than `max_intents_per_claim`,
  fails the claim closed: a `failure` status, a terminal state, zero intents,
  and `eshu_dp_iam_role_chain_fail_closed_total{reason}`.

The host keys every plugin edge on `writer_key = reducer/plugin/<producer id>` and the pack
keys its edges on `writer_key = iam_can_assume`, so the two writers' edges on
one pair are separate relationships and neither retract touches the other.

## Telemetry

The terminal frame carries counter deltas the host replays:

| Metric | Labels |
| --- | --- |
| `eshu_dp_iam_role_chain_chains_total` | `op` (`upsert`, `retract`) |
| `eshu_dp_iam_role_chain_fail_closed_total` | `reason` (`hop_bound_exceeded`, `intent_quota_exceeded`) |

## Run and test

```bash
GOWORK=off go test -race -count=1 ./...
GOWORK=off go vet ./...
GOWORK=off go test -run '^$' -bench BenchmarkReduce -benchmem .
```

`testdata/corpus.json` and `testdata/golden.json` are the shared fixture for
these tests and for the core end-to-end proof in
`go/internal/reducer/extensionhost/pilot`. Regenerate them with
`go test -run TestCorpusGolden -update`.

## Image

`Dockerfile` builds a static binary on a digest-pinned distroless non-root
base. The image needs no writable path and no network, so it runs under the
host's `--network none --read-only --cap-drop ALL --security-opt
no-new-privileges` sandbox. After pushing, pin the registry digest in
`manifest.yaml` (`spec.artifacts[].image`); the committed digest is a
placeholder.
