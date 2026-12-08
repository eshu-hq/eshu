# Cloud Security Finding Payloads (schema version 1)

This package holds the in-tree schema-version-1 mirror of the typed payload
structs for the provider-neutral `cloud_security_finding` fact kind
(`eshu-hq/eshu-sdk#118`, `eshu-hq/eshu#12404`).

- Go import path (in-tree mirror): `github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1`
- Canonical external SDK path: `github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1`

## Fact kind

| Fact kind | Struct | Decode function | Schema version |
| --- | --- | --- | --- |
| `cloud_security_finding` | `CloudSecurityFinding` | `factschema.DecodeCloudSecurityFinding` | `1.0.0` |

## Regeneration

After changing `CloudSecurityFinding` or its nested structs:

```bash
cd sdk/go/factschema
go generate ./...
cp schema/cloud_security_finding.v1.schema.json fixturepack/schema/cloud_security_finding.v1.schema.json
go test ./... -count=1
```

## Telemetry

None. This package defines data contracts only.
