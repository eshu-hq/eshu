# Cloudflare Fact Payloads (schema version 1)

This package holds the schema-version-1 typed payload structs for the
`cloudflare` fact family (`eshu-hq/eshu#12301`). A reducer or query handler
never reads `Envelope.Payload["some_key"]` directly; it decodes through the
parent `factschema` package's kind-keyed seam (`factschema.DecodeCloudflare*`)
and receives a validated struct.

- Go import path: `github.com/eshu-hq/eshu/sdk/go/factschema/cloudflare/v1`
- Module: `github.com/eshu-hq/eshu/sdk/go/factschema` (no `go/internal` imports)

## Purpose

Eight fact kinds decode through this package:

| Fact kind | Struct | Decode function |
| --- | --- | --- |
| `cloudflare_zone` | `Zone` | `factschema.DecodeCloudflareZone` |
| `cloudflare_dns_record` | `DNSRecord` | `factschema.DecodeCloudflareDNSRecord` |
| `cloudflare_waf_ruleset` | `WAFRuleset` | `factschema.DecodeCloudflareWAFRuleset` |
| `cloudflare_edge_rule` | `EdgeRule` | `factschema.DecodeCloudflareEdgeRule` |
| `cloudflare_zero_trust_tunnel` | `ZeroTrustTunnel` | `factschema.DecodeCloudflareZeroTrustTunnel` |
| `cloudflare_access_app` | `AccessApp` | `factschema.DecodeCloudflareAccessApp` |
| `cloudflare_logpush_job` | `LogpushJob` | `factschema.DecodeCloudflareLogpushJob` |
| `cloudflare_collection_warning` | `CollectionWarning` | `factschema.DecodeCloudflareCollectionWarning` |

## Required vs. optional fields

| Struct | Required fields | Enforcement |
| --- | --- | --- |
| `Zone` | `account_id`, `zone_id`, `zone_name`, `status` | `DecodeCloudflareZone` + JSON Schema |
| `DNSRecord` | `account_id`, `zone_id`, `record_id`, `record_name`, `normalized_record_name`, `record_type`, `proxied` | `DecodeCloudflareDNSRecord` + JSON Schema |
| `WAFRuleset` | `account_id`, `ruleset_id`, `name`, `kind`, `phase` | `DecodeCloudflareWAFRuleset` + JSON Schema |
| `WAFRuleSummary` (nested in `WAFRuleset.rule_summaries`) | `rule_id`, `action`, `enabled` | Checked-in JSON Schema + `collector/conformance` |
| `EdgeRule` | `account_id`, `zone_id`, `rule_id`, `rule_family`, `enabled` | `DecodeCloudflareEdgeRule` + JSON Schema |
| `ZeroTrustTunnel` | `account_id`, `tunnel_id`, `name`, `status` | `DecodeCloudflareZeroTrustTunnel` + JSON Schema |
| `AccessApp` | `account_id`, `app_id`, `name`, `app_type` | `DecodeCloudflareAccessApp` + JSON Schema |
| `LogpushJob` | `account_id`, `job_id`, `dataset`, `enabled`, `destination_scheme` | `DecodeCloudflareLogpushJob` + JSON Schema |
| `CollectionWarning` | `account_id`, `warning_kind`, `outcome` | `DecodeCloudflareCollectionWarning` + JSON Schema |

Required fields are non-pointer fields without `omitempty`. The `Decode*`
functions enforce top-level required fields, rejecting missing or explicitly
null top-level required keys with a classified `input_invalid` `*DecodeError`
naming the offending field. Nested `WAFRuleSummary` required fields (`rule_id`,
`action`, `enabled`) are enforced by the checked-in JSON Schema
(`schema/cloudflare_waf_ruleset.v1.schema.json`) and `collector/conformance`,
matching sibling families with nested structs (`aws/v1.DNSAliasTarget`,
`reducerderived/v1.CodeDriftedMember`, `semantic/v1.CodeEntityRef`). Optional
scalar fields are pointers with `omitempty`, and optional slice/map fields
carry `omitempty`.

## Privacy and security boundaries

These payloads carry structural and routing metadata only:

- No API tokens, secrets, or credentials.
- No raw WAF or edge rule expressions — only opaque `expression_fingerprint`
  hashes and rule metadata.
- No raw modified HTTP header values — only `modified_header_names`.
- No raw Logpush log bodies or destination credentials — only destination
  scheme, host, bucket, path prefix, and `destination_fingerprint`.
- Sensitive DNS record targets may be redacted (`target_redacted: true`) with a
  stable `target_fingerprint`.

## Changing these structs

Any field change here is a payload-schema change:

- **Additive optional field** (new pointer/slice/map with `omitempty`): minor.
  Add the field, regenerate schemas, and update the fixture-pack copies in the
  same change.
- **Remove, rename, or narrow a field, or widen the required set**: major.
  Requires a conversion shim in the parent `factschema` decode seam.

```bash
cd sdk/go/factschema
GOWORK=off go generate ./...
cp schema/cloudflare_*.v1.schema.json fixturepack/schema/
```

`TestCloudflareSchemasHaveNoDrift` fails the build on drift, and
`TestFixturePackSchemasMatchCanonical` locks the fixture-pack copies.

## Telemetry

None. This package has no runtime, network, queue, graph, or telemetry path.

## Related docs

- Parent module `README.md` (`sdk/go/factschema/README.md`).
- Issue `eshu-hq/eshu#12301`.
