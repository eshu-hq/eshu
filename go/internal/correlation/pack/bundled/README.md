# bundled

First-party `correlation-pack/v1` packs, embedded with `//go:embed`.

## Layout

- `manifest.yaml`: the pack list and each pack's wiring and grants. Currently
  registers the 5 AWS pilot packs (`ec2_uses_profile_materialization`,
  `iam_instance_profile_role_materialization`,
  `s3_external_principal_grant_materialization`, `s3_logs_to_materialization`,
  and `ec2_block_device_kms_posture_materialization`), the 6 Wave 0B packs
  (`iam_can_assume_materialization`, `ec2_instance_identity_materialization`,
  `rds_posture_materialization`, `s3_internet_exposure_materialization`,
  `security_group_cidr_materialization`, and
  `security_group_rule_materialization`), and the 2 code-metadata packs
  (`runtime_declaration_projection` and `codeowners_ownership`).
- `<family>/<pack>.yaml`: pack documents under `aws/` and `code/`.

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

No Go edit is needed for the code side: registering the entry adds the domain to
the named worker lane in `CanonicalWorkerLanes()` and builds the handler and
readiness gate from the entry. Deploying the pack is a separate step: add the
new domain to the same lane's `domains` in the Helm values or deploy overlay
(rendered as `ESHU_REDUCER_CLAIM_DOMAINS`), or no worker claims it. The Helm
parity test `TestHelmReducerFourPlusOneValuesParityWithCanonicalLanes` enforces
that the two lists match one to one. See `go/internal/reducer/rulepack/README.md`
for the entry fields and the fail-closed checks.

## Invariants

- Embedded packs may omit `digest`; when set it must match the pack's canonical
  digest.
- A pack may write only the labels and edge types its entry grants.
