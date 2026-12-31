# replay/cassette

Credential-free collector replay from a pre-recorded JSON cassette file.

## Purpose

Collector cassettes let the e2e test suite run every credentialed collector
without live cloud credentials. A cassette captures the collector output (scope
identity, generation metadata, and fact envelopes) of one production-equivalent
collection run. The `Source` type replays that output as if the collector ran
live, satisfying `collector.Source` without network calls or SDK dependencies.

## Cassette file format

```json
{
  "collector": "kubernetes_live",
  "schema_version": "1",
  "scopes": [
    {
      "scope_id": "kubernetes_live:cluster:supply-chain-demo",
      "source_system": "kubernetes_live",
      "scope_kind": "cluster",
      "collector_kind": "kubernetes_live",
      "partition_key": "kubernetes_live:cluster:supply-chain-demo",
      "metadata": { "cluster_name": "supply-chain-demo" },
      "generation_id": "cassette-k8s-scd-gen1",
      "observed_at": "2026-06-25T00:00:00Z",
      "trigger_kind": "snapshot",
      "facts": [
        {
          "fact_kind": "kubernetes_live.pod_template",
          "stable_fact_key": "kubernetes_live:cluster:supply-chain-demo:deployment:default:supply-chain-demo",
          "schema_version": "1.0.0",
          "collector_kind": "kubernetes_live",
          "fencing_token": 1,
          "source_confidence": "observed",
          "payload": {
            "cluster_id": "supply-chain-demo",
            "namespace": "default",
            "name": "supply-chain-demo",
            "kind": "Deployment"
          }
        }
      ]
    }
  ]
}
```

Required fields per scope: `scope_id`, `source_system`, `scope_kind`,
`collector_kind`, `generation_id`, `observed_at`.

Required fields per fact: `fact_kind`, `stable_fact_key`, `schema_version`,
`payload` (use `{}` for an empty payload).

## Canonical cassette locations

Cassettes shipped with the repository live at:

```
testdata/cassettes/<collector>/<recording>.json
```

For example:
- `testdata/cassettes/vulnerabilityintelligence/vuln-collector-nvd.json` (digest-pinned collector recording)
- `testdata/cassettes/cloudresource/ifa-cloud-resource-family.json` (internal reducer replay family fixture)

## Wiring in a collector binary

All credentialed collector binaries expose `-mode=cassette -cassette-file=<path>`.
Example:

```bash
collector-kubernetes-live \
  -mode=cassette \
  -cassette-file=/path/to/recorded-cassette.json
```

The `buildCassetteService` function in each binary's `service.go` wires
`cassette.NewSource(cassettePath)` as the source.
