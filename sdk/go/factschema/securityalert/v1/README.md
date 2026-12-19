# securityalert/v1

Schema-version-1 typed payload struct for the `security_alert` fact family
(Contract System v1 §3.1). This is a standalone package under the public
`sdk/go/factschema` contracts module; it must not import Eshu internals.

## Fact kinds

| Fact kind | Struct | Wired consumer(s) |
| --- | --- | --- |
| `security_alert.repository_alert` | `RepositoryAlert` | reducer `security_alert_reconciliation` + `supply_chain_impact` |
| `security_alert.code_scanning_alert` | `CodeScanningAlert` | none yet (eshu-sdk#110) |
| `security_alert.secret_scanning_alert` | `SecretScanningAlert` | none yet (eshu-sdk#110) |

`security_alert.repository_alert` is one repository-scoped security alert
reported by an external provider (GitHub Dependabot today). It is **provider
source evidence**: the alert's own state is never itself promoted as canonical
graph truth. It does drive the reconciliation read surface and seed
supply-chain-impact findings (see the accuracy boundary below), but the typed
decode is output-preserving on both.

## Code and secret scanning alerts

`CodeScanningAlert` and `SecretScanningAlert` reuse `RepositoryAlert`'s
identity conventions (`repository_id`, `provider`, `provider_alert_id`,
`provider_alert_number`, `provider_state`, `repository_name`, `source_url`,
RFC 3339 timestamps, `correlation_anchors`, `collector_instance_id`) and add
`provider_repository_id`. Both are net-new strict kinds: decode rejects a blank
required field as `input_invalid`.

Both kinds also carry `RepositoryAlert`'s collection-coverage fields
verbatim (`source_freshness`, `collection_coverage_state` with the
`complete`/`incomplete` vocabulary, `collection_truncated`,
`collection_pages_fetched`, `collection_state_filter`,
`collection_incomplete_reasons`), added as an additive minor (#12785). The
reducer folds them into one coverage verdict per generation: only an
explicit `complete` stamp on every alert of a whole generation, with no
truncation, proves the collection complete enough to sweep out-of-window
rows; an absent stamp is an unstamped legacy generation and proves nothing.
The coverage fields are collector bookkeeping scalars and counters — on
`SecretScanningAlert` the closed-key decode now admits exactly them, and
the reader-first rollout below applies: the collector allowlist, the
decoder, and the deployed pin must all carry them before any collector
stamps a secret scanning alert.

| Struct | Required | Notes |
| --- | --- | --- |
| `CodeScanningAlert` | `repository_id`, `rule_id` | No snippet, SARIF message text, or dismissal comment. |
| `SecretScanningAlert` | `repository_id`, `secret_type` | Metadata only. `validity` and `resolution` are closed enums. |

`SecretScanningAlert` is metadata only, enforced three ways:

1. The struct declares no field that can carry the raw secret, a snippet, or
   free text (`secret`, `secret_value`, `match`, `snippet`, `token`,
   `resolution_comment`, ...), and no open map or nested object.
2. `DecodeSecurityAlertSecretScanningAlert` is closed-world: any payload key
   the struct does not declare dead-letters as `input_invalid`. Its errors name
   the key, never the value.
3. The collector module closes the root key set on the schema `1.x` line
   (prereleases included): only the fields `SecretScanningAlert` declares are
   admitted, values must be a scalar, null, or an array of strings, and any
   undeclared root key fails closed before the context-free redaction
   allowlist (`token_count`, `token_policy_join_keys`, ...) can exempt it. It
   admits `secret_type` and `secret_type_display_name` only on this kind at
   schema release versions `1.x.y`, as string or null, and rejects
   raw-value-shaped keys (`snippet`, `match`, `value`, `raw`, `plaintext`,
   `resolution_comment`) at any depth. A drift test in the collector module
   keeps its allowlist equal to this schema's properties.

### Reader-first rollout and the collector pin

`security_alert.secret_scanning_alert` is **reader-first / admission-first**.
A new field must land in both the `collector` closed root-key allowlist
(`collector/security_alert_validation.go`) and this package's struct and
decoder, and that version must be deployed to the host, before any collector
emits the field. A collector that emits it earlier is rejected at host
admission, and a field admitted without the decoder change dead-letters as
`input_invalid`.

Any producer or host adopting this kind must pin
`github.com/eshu-hq/eshu-sdk/collector` at or after the eshu-hq/eshu-sdk#110
merge commit, in lockstep with this `factschema` version. An older `collector`
pin does not enforce the closed allowlist, so it would admit undeclared root
keys (for example `excerpt` or `token_count`) and commit them to fact storage
before this decoder rejects them.

The JSON Schema stays open at the top level like every other schema here:
collector conformance refuses `additionalProperties: false`. The schema
declares no raw-secret property; `decode_secret_scanning_canary_test.go` locks
the struct, schema, decode, and fixtures.

## Required field

For `RepositoryAlert`, `repository_id` is the only required field. It is the repository/provider join
anchor both reducer consumers key on:

- the reconciliation read surface
  (`GET /api/v0/supply-chain/security-alerts/reconciliations`) keys its
  `SecurityAlertReconciliationFactFilter` on it, and
- the supply-chain-impact seeder (`securityAlertCanSeedImpact`) already required
  a non-empty `repository_id` before a security alert could contribute a
  finding.

Both collector emitters always set it (the per-repository Dependabot envelope
derives it from the committed scope; the org alert-runtime source path stamps
the per-repository id). A collector regression that drops the key now
dead-letters as `input_invalid` on both consumers instead of producing a
blank-repository reconciliation row or an empty-identity impact finding.

Every other field is optional: two collector paths emit this one kind with
different field coverage (the Dependabot envelope sets provider/advisory/
dependency fields; the alert-runtime source path additionally sets
`repository_name`, `source_freshness`, and the `collection_*` coverage fields),
so requiring any of them would dead-letter half of this kind's real traffic.

## Accuracy boundary (why this family is delicate)

The single reducer decode site (`ExtractProviderSecurityAlerts`,
`go/internal/reducer/securityalert/reconciliation.go`) feeds **two** consumers:
the reconciliation read surface and the `supply_chain_impact` seeder
(`appendSecurityAlertImpactFindings`). The typed struct mirrors the existing
wire payload EXACTLY — no field is added, renamed, narrowed, or widened — so the
migration cannot change what flows into `supply_chain_impact` truth. The only
behavior change is that a `repository_alert` missing `repository_id` now
dead-letters per-fact on both consumers rather than silently producing an
empty-identity row/finding. Valid facts produce byte-identical reconciliation
decisions and byte-identical impact findings.

## Normalization discipline

The struct models the raw container shapes the collector emits (`cvss`
`map[string]any`, `epss` `map[string]string`, `cwes` `[]map[string]string`); the
reducer applies its own trim / drop-empty normalization to those containers
after decode, preserving the pre-typing output byte-for-byte. The decode itself
stays a faithful mirror of the wire payload.

## Regeneration

After changing any struct here, from the module root:

```bash
cd sdk/go/factschema
go generate ./...
go test ./... -count=1
```

`go generate` rewrites `schema/security_alert.*.v1.schema.json`; copy each to
`fixturepack/schema/` in lockstep (the fixture pack embeds a copy because
`go:embed` cannot reach a sibling directory), and keep the
`fixturepack/payloads/security_alert.*.{valid,invalid}.json` fixtures current.
