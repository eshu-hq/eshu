# extensionhost/pilot

End-to-end proof for the Tier-3 reducer pilot in
[`examples/reducers/iam-role-chain`](../../../../../examples/reducers/iam-role-chain/README.md).
This package holds tests only. It builds the pilot the way a standalone
repository would (`GOWORK=off`, `-mod=readonly`, no `replace` directive) and
runs the binary out of process through `extensionhost.Host`.

## What it proves

| Test | Claim |
| --- | --- |
| `TestPilotUIDMatchesCoreCloudResourceUID` | The pilot's endpoint uid equals `payload.CloudResourceUID`. |
| `TestPilotThroughProcessRunnerMatchesGolden` | After each of two generations, the plugin's edges in the graph match the pilot's committed golden digests. Host stamps (`writer_key`, scope, `rule_pack`) are on every edge, and the pilot writes no nodes. |
| `TestPilotMatchesPackPlusIndependentClosure` | The bundled Tier-2 `iam_can_assume` pack and the pilot run into one graph. Every plugin chain is a pair whose shortest path over the pack's one-hop edges takes two or more hops, with that hop count; every such pair has a chain; every `via` list is a real pack path. Neither writer's retract removes the other's edges. |
| `TestPackAndPluginEdgesCoexistOnOnePair` | When both writers hold `CAN_ASSUME` on one pair, the pair carries two relationships, in either run order, and each retract deletes only its own. |
| `TestPilotConcurrentRetriesConverge` | Eight concurrent retries of one claim leave the golden graph (run it with `-race`). |
| `TestPilotGrantGatesCommitNothing` | No grant refuses activation; an edge grant bound to another domain or scope kind refuses the claim with `ErrGrantDenied` and an empty graph. |
| `TestPilotRefusesExpiredClaim` | A claim past its deadline commits nothing. |
| `TestCoreCanAssumeWritersAreKeyed` | The grant condition: every core `CAN_ASSUME` writer keys its MERGE on `writer_key`, and no unreviewed Go code names `CAN_ASSUME`. |

`memgraph_test.go` models the generic writers' Cypher: endpoints are matched,
never created; the relationship MERGE includes `RelationshipIdentityKeys`;
`PreserveForeignOwner` skips another owner's relationship; pair and scope
retracts are fenced by scope, `evidence_source`, and `rule_pack`.

Build-tagged proofs:

| File (tag) | Claim |
| --- | --- |
| `neo4j_live_test.go` (`live_neo4j_answer_truth`) | On Neo4j 5.26 with the real generic writers: the golden graph after gen-1 and after four concurrent gen-2 retries; pack and plugin relationships coexist on one pair in both run orders; one pack run upgrades legacy unkeyed pack edges to exactly one keyed edge. Enrolled as a `ci` live test. |
| `oci_test.go` (`reducer_pilot_oci`) | The pilot image, built from its Dockerfile and pushed to a throwaway local registry, runs by its `repo@sha256` digest through `OCIRunner` with `--network none --read-only --cap-drop ALL --security-opt no-new-privileges` as a non-root user, produces the golden graph, and leaves no container, image, or registry behind. Needs Docker. Runs in CI as the `reducer-pilot-oci` gate. |

`bench_test.go` compares `host.Run` with `ProcessRunner` against the same host
fed the pilot's captured stdout in process. Both use discard writers.

## Running

```bash
cd go
GOTOOLCHAIN=go1.26.12 go test -race -count=1 ./internal/reducer/extensionhost/pilot/

# Live Neo4j (any Neo4j 5.26 with auth none or ESHU_NEO4J_USERNAME/PASSWORD).
ESHU_CYPHER_BOLT_DSN=bolt://127.0.0.1:7687 GOTOOLCHAIN=go1.26.12 \
  go test -tags live_neo4j_answer_truth -count=1 ./internal/reducer/extensionhost/pilot/

# Digest-pinned OCI (Docker, network for the base images and registry:2).
GOTOOLCHAIN=go1.26.12 go test -tags reducer_pilot_oci -count=1 \
  -run TestPilotThroughDigestPinnedOCIRunner ./internal/reducer/extensionhost/pilot/

# Overhead. A prebuilt pilot keeps the go build child out of child max RSS.
(cd ../examples/reducers/iam-role-chain && GOWORK=off go build -o /tmp/iam-role-chain ./cmd/iam-role-chain)
ESHU_PILOT_BINARY=/tmp/iam-role-chain GOTOOLCHAIN=go1.26.12 \
  go test -run '^$' -bench BenchmarkHost -benchtime=30x -count=6 ./internal/reducer/extensionhost/pilot/
```

The first test in a process builds the pilot binary into a temporary
directory, which `TestMain` removes. The build needs the pilot's module
dependencies in the module cache; core's `go.mod` pins the same versions.

## Contributor notes

- Keep the pilot's golden files as the single source of expected output.
  Regenerate them in the pilot module (`go test -run TestCorpusGolden -update`),
  never from this package.
- When a new core writer of `CAN_ASSUME` appears, key it on `writer_key`
  before adding it to `canAssumeLiteralSites` in `writers_test.go`.
