# portability

Pure, deterministic replatforming classifier used by the IaC handler family's
`GET /api/v0/replatforming/posture` and
`GET /api/v0/replatforming/rogue-resources` routes.

## Contract

- `ParseTarget(raw)` — `gcp` (default for empty), `azure`, or `kubernetes`;
  anything else is an error the handler answers with 400.
- `Classify(resourceType, target)` — returns `Classification{PortabilityTier,
  TargetEquivalent, MigrationEffort, MigrationNotes}`. Lookup order:
  1. exact rule (`rules.go`),
  2. longest matching family prefix (`families.go`),
  3. GCP-native types (`google_*`, `gcp_*`, `*.googleapis.com/*`) stay in
     place for a GCP target,
  4. fallback: `managed_equivalent`, `medium`.
  Resource types are matched case-insensitively after trimming whitespace.
- `IsEphemeral(resourceType)` / `EphemeralTypes()` — runtime or
  parent-owned sub-resources (ENIs, ECS tasks, security group rules, ELBv2
  listener rules, ECR images and lifecycle policies, CloudWatch log groups,
  EBS volumes and snapshots, and similar). `EphemeralTypes` returns a sorted
  copy suitable for a Cypher `NOT r.resource_type IN $ephemeral_types` filter.

## Files

- `classify.go` — types, `ParseTarget`, `Classify`, ephemeral set.
- `rules.go` — exact per-type rules.
- `families.go` — prefix family rules, sorted longest first.

## Rules for changes

- Every rule must carry a mapping for every target and non-empty notes;
  `TestClassifyEveryRuleIsComplete` enforces it.
- Keep the package free of I/O and query imports.
