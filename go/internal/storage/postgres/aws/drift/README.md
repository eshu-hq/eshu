# postgres/aws/drift

Postgres evidence loaders for AWS cloud-runtime drift: observed AWS
resources, active Terraform-state rows, and resolved Terraform-config rows
joined by ARN.

| Symbol | Purpose |
|---|---|
| `PostgresAWSCloudRuntimeDriftEvidenceLoader` | Loads the ARN-keyed evidence join for one sealed AWS generation. Construct directly; `LoadAWSCloudRuntimeDriftEvidence` is the entry point. |
| `LoadConfigByStateScope`, `LoadTerraformConfigByStateScope` | Provider-neutral config-resolution engine shared with the multi-cloud loader. |
| `AWSCloudRuntimeDriftFindingStore` | Reads and writes drift findings (`NewAWSCloudRuntimeDriftFindingStore`, `NewAWSCloudRuntimeDriftFindingReader`). |
| `PostgresAWSCloudRuntimeDriftReadinessChecker` | Gates readiness on pending state-snapshot evidence. |
| `AWSCloudRuntimeDriftAdmissionBeginner` | Opens the admission transaction the drift writer commits atomically. |
| `PostgresAWSCloudRuntimeDriftFencingTokenIssuer` | Issues fencing tokens for drift admission. |
| `CloudObservedValueAttributes`, `StateDeclaredValueAttributes` | Comparable-value decoders shared verbatim with the multi-cloud loader. |
| `DecodeAWSCloudRuntimeDriftFindingPayload` | Decodes stored finding payloads, shared with the aggregate findings reader. |

## Gotchas / invariants

- **Shared engine, one decision:** the multi-cloud loader converts its struct
  to `PostgresAWSCloudRuntimeDriftEvidenceLoader` and calls
  `LoadConfigByStateScope`; keep that struct conversion compiling by keeping
  both structs' fields identical in order and type.
- **Fail closed on ownership:** scopes without a provable single config owner
  report an owner issue instead of rows; absent config is never unmanaged.
- **Redaction boundaries:** container definitions are parsed only through the
  allowlisted extractors; the ECS `containers` attribute and the Terraform
  `container_definitions` string are never read generically.
- **No upward imports:** this package imports only `db`, `array`, `scalars`,
  `tfstate`, `redact`, and contract packages — never the parent `postgres`
  package.
