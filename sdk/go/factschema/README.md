# Fact Schema Contracts

> **Legacy / Canonical Replacement:** `github.com/eshu-hq/eshu/sdk/go/factschema`
> is **legacy and in-tree gate input only** (not a mirror of `eshu-sdk`).
> New external collectors must import the canonical GA module from
> [`eshu-hq/eshu-sdk`](https://github.com/eshu-hq/eshu-sdk):
> `github.com/eshu-hq/eshu-sdk/factschema@v0.1.0`. See
> [SDK Compatibility](../../../docs/public/extend/index.md#sdk-compatibility-and-versioning).

This module defines the versioned collector-to-reducer **payload** contracts
described in Contract System v1 §3.1, "The contracts module"
(`docs/internal/design/contract-system-v1.md`), and its contributor summary
(`docs/internal/contract-system-contributor-summary.md`). It intentionally
does not import `github.com/eshu-hq/eshu/go/internal` packages — the same
constraint `sdk/go/collector` already satisfies. Both collector repositories
and the core reducer depend on this module; they never depend on each other.

The migration is incremental, family by family (Contract System v1 §7,
`docs/internal/design/contract-system-v1.md`). Typed families include:

- **aws / iam / security-group** — `aws/v1` and `iam/v1` (underscore kinds).
- **incident** — `incident/v1`: the incident-context and incident-routing kinds
  (`incident.record`, `incident.lifecycle_event`, `change.record`,
  `incident_routing.applied_pagerduty_resource`,
  `incident_routing.applied_alert_route`,
  `incident_routing.observed_pagerduty_service`,
  `incident_routing.observed_pagerduty_integration`,
  `incident_routing.coverage_warning`). This is the first family with **dotted**
  wire kinds; the `FactKind*` constants and schema filenames match the dots the
  collector already emits (for example `incident.record.v1.schema.json`).
- **reducerderived** — `reducerderived/v1`: governed reducer-owned finding
  payloads such as `reducer_supply_chain_impact_finding`,
  `reducer_aws_cloud_runtime_drift_finding`, and
  `reducer_multi_cloud_runtime_drift_finding`. These are emitted by reducer
  writers after source facts have already been admitted.
  `reducer_supply_chain_impact_finding` carries `environment_evidence`, an
  optional `map[string]string` keyed by the same environment names as
  `environments`, whose values are the closed pair `deploy_event` (a provider
  deployment event was observed at the deploying run's commit) and `declared`
  (the CI-declared workflow job gate alone). The two collections are siblings,
  not a replacement: a reader that only knows `environments` keeps working.
  It also carries `ci_declared_artifact_digest` and `ci_declared_image_ref`
  (issue #5469), optional `*string` fields holding the matched
  `cicd_run_correlation` deployment's OWN declared artifact identity — baked
  only for a strong-branch match (digest or image-ref equality), never
  borrowed from the finding's own `subject_digest`/`image_ref`. Both are
  additive-optional: a finding written before #5469 carries neither key, and
  decodes with both fields nil.
- **vulnerabilitysuppression** — `vulnerabilitysuppression/v1`: the
  `vulnerability.suppression` payload shared by VEX, operator-policy, and
  provider-dismissal producers. Identity, source, justification, author,
  authorship time, and the compound suppression scope are required.

Optional plaintext structural fields (eshu-hq/eshu-sdk#111) sit next to the
fingerprint fields on the GCP DNS, IAM policy, and image kinds, every Vault
kind, the Jira `work_item.record` and `work_item.external_link` kinds, and the
documentation document, section, and link kinds. The new
`vault_identity_group` kind (schema `1.0.0`) types Vault identity groups. No
added key name matches the collector's sensitive-key heuristic, Vault payloads
never carry secret values or credentials, and work-item payloads never carry
email addresses or URL query credentials. See the `gcp/v1`, `secretsiam/v1`,
`workitem/v1`, and `documentation/v1` READMEs.

## Compatibility

- Go module path: `github.com/eshu-hq/eshu/sdk/go/factschema`
- JSON Schema artifacts: `schema/<kind>.v1.schema.json`, generated with
  [`invopop/jsonschema`](https://github.com/invopop/jsonschema). One artifact
  per typed fact kind; the file name is the wire kind plus `.v1.schema.json`,
  including the dot for a dotted kind.

## Contracts

- `Envelope` — the canonical fact envelope: `fact_kind`, `schema_version`,
  `stable_fact_key`, `scope_id`, `generation_id`, `collector_kind`,
  `source_confidence`, `observed_at`, `is_tombstone`, `source_ref`, and the
  raw `payload` map.
- `aws/v1.Resource`, `iam/v1.Permission`, `incident/v1.IncidentRecord`,
  `reducerderived/v1.SupplyChainImpactFinding`, and their siblings — the typed
  payload structs, one per fact kind, under each family's `<family>/v1` package.
- `Decode<Kind>(env Envelope) (<Struct>, error)` — the kind-keyed decode seam
  (for example `DecodeAWSResource`, `DecodeIncidentRecord`). Reducer handlers
  call this instead of reading `env.Payload["some_key"]` directly.
- `Encode<Kind>(<Struct>) (map[string]any, error)` — the emit-side counterpart
  collectors use to build an `Envelope.Payload` from a typed struct.
- `DecodeError` — the classified error type `decodeAndValidate` returns for
  a malformed or incomplete payload, carrying `Classification` (currently
  always `ClassificationInputInvalid`, `"input_invalid"`) and `Field` when the
  failure is produced by a named field check (missing/null required key when
  `Err == nil`, or a named field-level validator when `Err != nil`; generic
  `decodeMapIntoWith` whole-payload JSON unmarshal type/shape errors and
  unsupported schema majors leave `Field` empty).

## Required vs. optional fields

Contract System v1 §3.1 fixes the rule this module follows everywhere:

> Required payload fields are non-pointer struct fields validated on decode.
> Optional fields are pointers or `omitempty`.

`aws/v1.Resource` demonstrates both: `AccountID`, `ResourceID`, `Region`, and
`ResourceType` are non-pointer fields with no `omitempty` tag (required);
`Name` (`*string`) and `Tags` (`*map[string]string`, `omitempty`) are pointers
(optional). The generated schema's `"required"` array lists exactly the four
required fields — `schema_gen_test.go` fails if the struct and the checked-in
schema ever disagree.

`Tags` is a pointer to a map, not a plain map, so the two "empty" states stay
distinct across a round trip: a nil pointer means the collector did not observe
tags (omitted from the payload), while a non-nil pointer to an empty map means
the collector observed zero tags (marshals as `"tags":{}` and round-trips back
to a non-nil empty map). A plain map with `omitempty` could not express
"observed empty" — an empty map would be omitted and decode back as nil.

A required field that is **absent** from `Envelope.Payload`, or present with an
explicit JSON null, decodes to a `*DecodeError` with
`Classification == ClassificationInputInvalid` naming the field. A
present, non-null but empty value (for example the empty string) decodes
successfully, since an empty string is a valid (if unusual) observed value.
Only an absent key or an explicit null is rejected — this is what stops a
missing required identity from silently becoming an empty-string graph node.

## Decode seam and classified errors

The typed decoder also accepts `encoding/json.Number` values from a
number-preserving `json.Decoder`. Integer fields accept mathematically integral
decimal and exponent forms within the target Go integer range. Fractional
values, malformed tokens, and out-of-range integers return classified
`input_invalid` errors for integer fields. Float fields accept finite JSON
numbers, including fractions, with normal float64 rounding; malformed tokens
and values outside the finite float64 range return `input_invalid`. The
historical float64 and in-memory integer input paths remain available. This
is a decoder correction; the wire schema and fixture bytes do not change.

```go
resource, err := factschema.DecodeAWSResource(env)
if err != nil {
    var decodeErr *factschema.DecodeError
    if errors.As(err, &decodeErr) {
        // decodeErr.Classification == factschema.ClassificationInputInvalid
        // decodeErr.Field names the missing required key (Err == nil) or the
        // key rejected by a named field-level validator (Err != nil); generic
        // decodeMapIntoWith whole-payload unmarshal/shape failures leave Field empty.
    }
    // dead-letter, never proceed with a zero-value resource.
}
```

`ClassificationInputInvalid` is this module's **own** string constant
(`"input_invalid"`), not an import of `go/internal/projector`'s dead-letter
triage classes — that would violate the no-internal-imports rule below. The
reducer maps this classification to its own triage class by string value.

### Decode options

Kind-specific `Decode*` functions accept variadic `DecodeOption` values.
Passing none preserves the historical decode exactly, so an existing caller is
never affected. The options are opt-in performance knobs, not behavior changes.

`WithoutAttributesRemainder()` is for a **named-field-only** hot caller — one
that reads only named struct fields and never reads a polymorphic struct's
`Attributes` pass-through map. The default decode rebuilds `Attributes` (a fresh
map of every non-named payload key) on every call, and on a wide-`Attributes`
payload that rebuild dominates the decode cost. The option skips it, leaving
`Attributes` nil while every named field decodes identically (issue #4865):

```go
// go/internal/relationships/gcp_evidence.go reads only source/target/type and
// never Relationship.Attributes, so it opts out of the discarded remainder.
rel, err := factschema.DecodeGCPCloudRelationship(env, factschema.WithoutAttributesRemainder())
```

A caller that reads `.Attributes` (for example the reducer's own decode site)
MUST NOT pass this option; it stays on the default full-remainder decode.

The remainder convention is explicit. Only a field named `Attributes` with the
exact type `map[string]any` and tag `json:"-"` captures otherwise-unmodeled
payload keys. A field with its own normal tag, including
`json:"attributes,omitempty"`, is decoded as a named field and never suppressed
by `WithoutAttributesRemainder()`. This keeps fully typed payloads such as
Terraform-state resources and warning facts separate from the intentional
open-object `Resource` and `Relationship` envelopes.

## Schema generation

`internal/schemagen` reflects each fact kind's typed struct into a JSON
Schema using `invopop/jsonschema`, with `DoNotReference: true` so a flat
struct inlines directly instead of producing `$defs`/`$ref` indirection.
Regenerate the checked-in artifacts with:

```bash
cd sdk/go/factschema
go generate ./...
```

This must be run, and the result committed, whenever a payload struct's
fields change. `schema_gen_test.go` regenerates the schema in memory on
every `go test` run and fails the build if it no longer matches the
committed artifact — schema drift is a test failure, not something only a
separate CI diff gate would catch.

## Loading a committed schema at runtime

`SchemaBytes(kind string) ([]byte, bool)` (`schema_bytes.go`) embeds
`schema/*.json` directly in this package via `//go:embed` and returns the raw
bytes for one fact kind, or `ok == false` when the module ships no schema for
it. The embed lives here — not duplicated — because `schema/` is a direct
child of this package, so `go:embed` can reach it without a sibling-directory
copy (contrast `fixturepack`, one directory over, which embeds its own copy of
`schema/` because it cannot reach this package's directory). Callers that need
schema bytes as part of a larger fixture-pack (curated example payloads,
kind-list helpers) should keep using `fixturepack`; `SchemaBytes` is for a
caller that only needs one committed schema's bytes to hand to a validator,
such as the runtime conformance test in `go/internal/extensionconformance`
that checks a real emitter's payload against its own committed schema.

## Envelope adapter unification

Eshu has three package-specific envelope shapes for the same fact concept:

1. `factschema.Envelope` (this module),
2. `go/internal/facts.Envelope` (the durable reducer-side representation),
3. `sdk/go/collector.Fact` (the wire-protocol collector-side representation).

Their field names and JSON tags cannot be collapsed without changing public SDK
wire compatibility or the durable internal fact shape. The unification point is
therefore the generated core adapter in `go/internal/factenvelope`, which maps
`sdk/go/collector.Fact` into `go/internal/facts.Envelope` and adapts
`facts.Envelope` into this module's `Envelope` for Decode calls. This module
remains standalone and imports no Eshu internals.

## Fixtures and tests

`decode_test.go` is the TDD-first suite for the decode seam: missing
required field (classified error, zero-value struct never returned),
present-but-empty required field (decodes successfully), round trip (typed
struct → payload map → decoded struct, both with and without optional
fields present), and unsupported schema major. It also holds the
single-source-of-truth locks: `TestDerivedKeySetsMatchGeneratedSchemas`
asserts the reflectively derived required/known key sets equal each generated
schema's `required` and `properties`, `TestPayloadStructShapeConvention` bans
the field shapes that would make "required" ambiguous, and
`TestPayloadContractsCoverAllSchemas` fails if a schema file has no registered
payload contract — so adding a fact kind cannot skip these checks.

`fields_test.go` covers the reflective derivation itself (`payloadKeySetOf`,
`parseJSONTag`) that both the decode seam and those locks depend on.

`schema_gen_test.go` is the drift gate described above.

The locks in `decode_test.go` are reflective, so they cover a new payload field
without being edited — which also means they cannot say what a specific field's
contract is meant to be. A field whose optionality or value vocabulary is
load-bearing gets a named regression test alongside them;
`decode_reducerderived_test.go` is the current example, pinning
`reducer_supply_chain_impact_finding.environment_evidence` as an
additive-optional string-valued map that round-trips, stays out of the schema's
`required` set, and stays off the wire when empty, plus
`ci_declared_artifact_digest`/`ci_declared_image_ref` (issue #5469) as
additive-optional string fields that round-trip, decode cleanly with both
absent on a payload written before #5469 existed, and stay out of the
schema's `required` set. Add such a test in its own file rather than growing
`decode_test.go`, which is already at its `//nolint:filelength` ceiling.

No-Observability-Change: this module has no runtime, network, queue, graph,
or telemetry emission path, the same as `sdk/go/collector`. Runtime
telemetry for the decode seam, once reducer handlers call it, is owned by
the migration PRs in Contract System v1 §7, not by this scaffold.

Number-preserving integer slices (`[]int` and `[]int32`) use the same exact
decimal conversion as scalar fields. Mixed legacy members retain their JSON
conversion, including null-to-zero; invalid numbers fail with bounded errors.
