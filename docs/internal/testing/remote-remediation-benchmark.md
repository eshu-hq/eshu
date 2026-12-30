# Remote Remediation Benchmark

Use this benchmark after collector, reducer, graph, or query changes that can
affect full-chain supply-chain remediation proof. It promotes the target-story
remote E2E proof into a repeatable measurement from a known CVE/package anchor
to API/MCP remediation packet parity.

> Retired wrapper script (`#13376`): the standalone remediation benchmark
> wrapper script was retired after its underlying target-story verifier
> remained the active entry point. Run `scripts/verify_remote_e2e_target_story.sh`
> directly (and `scripts/tests/test-verify-remote-e2e-target-story.sh` for its
> self-tests) after the remote stack converges.

The manifest contract below documents the public-safe target-story fields kept
in operator-local environments:

The target-story manifest must include:

```json
{
  "target_repository_id": "operator-local",
  "expected_image_digest": "sha256:<digest>",
  "remediation_benchmark": {
    "cve_id": "CVE-YYYY-NNNN",
    "package_id": "pkg:ecosystem/name"
  }
}
```

Keep the manifest and raw transcripts outside the repository. The public
artifacts contain only commit SHA, image digest, issue references, wall time,
queue state, fact-count and graph-write aggregates, API/MCP parity state, and
missing-evidence counts/classes.

If `/api/v0/index-status` does not expose public-safe `fact_counts` and
`graph_writes`, provide an operator-local aggregate JSON file through
`ESHU_REMOTE_E2E_BENCHMARK_COUNTERS_FILE`. The file must contain only aggregate
objects:

```json
{
  "fact_counts": {
    "fact_records": 123,
    "supply_chain": 12
  },
  "graph_writes": {
    "total": 9,
    "relationship_edges": 4
  }
}
```

The benchmark fails if the queue is not terminal, if fact or graph-write counts
are missing, if the API and MCP `explain_supply_chain_impact` packets disagree,
or if the explanation does not reach an owner/remediation packet. Raw API
responses, MCP responses, provider values, URLs, local paths, tokens, account
ids, repository names, and package names stay operator-local.

Focused target-story verifier self-test:

```bash
bash scripts/tests/test-verify-remote-e2e-target-story.sh
```
