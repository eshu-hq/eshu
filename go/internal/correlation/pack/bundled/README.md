# bundled

First-party `correlation-pack/v1` packs, embedded with `//go:embed`.

## Layout

- `manifest.yaml`: the pack list and each pack's wiring and grants.
- `<family>/<pack>.yaml`: pack documents, for example `aws/s3_logs_to.yaml`.

## Adding a pack

Drop the pack document under a family directory and add one entry to
`manifest.yaml`:

```yaml
packs:
  - file: aws/s3_logs_to.yaml
    domain: s3_logs_to_rule_pack
    worker_lane: reducer-cloud-infra
    readiness_keyspace: cloud_resource_uid
    readiness_phase: canonical_nodes_committed
    grants: {labels: [CloudResource], edge_types: [LOGS_TO]}
    edges:
      LOGS_TO: {source_label: CloudResource, source_key: uid, target_label: CloudResource, target_key: uid}
```

No Go edit is needed: the domain, worker lane, handler, and readiness gate are
all derived from the entry. See `go/internal/reducer/rulepack/README.md` for
the entry fields and the fail-closed checks.

## Invariants

- Embedded packs may omit `digest`; when set it must match the pack's canonical
  digest.
- A pack may write only the labels and edge types its entry grants.
