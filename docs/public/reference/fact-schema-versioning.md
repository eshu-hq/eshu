# Fact Schema Versioning and Reducer Guarantees

This page defines fact payload schema compatibility, code-first fact-family contract generation, and the delivery/supersession guarantees the reducer provides to collectors. For envelope fields and fact families, see [Fact Envelope Reference](fact-envelope-reference.md).

## Schema Identity and Compatibility Rules

Every fact schema crossing collector, storage, projector, reducer, or query boundaries is identified by `fact_kind`, semantic `schema_version`, `collector_kind`, and `source_confidence`. Core fact kinds are owned by Eshu (`go/internal/facts`: `CoreFactKinds()`, `IsCoreFactKind(kind)`); optional components must use namespaced kinds (reverse-DNS or collision-resistant prefix) and cannot collide with core or another installed component (same component ID with same major version set is the only local shared-ownership case).

| Bump | Meaning | Runtime behavior |
| --- | --- | --- |
| Major | Breaking semantic change, removed/redefined field. | `unsupported_major` — rejected fail-closed; no silent fallback. |
| Minor | Backward-compatible additive change. | `unsupported_minor` — not authoritative until runtime declares support. |
| Patch | Docs/bug fix/non-semantic correction. | `supported` — must stay backward-compatible. |

Go source of truth (`go/internal/facts`): `SchemaVersion(kind)`, `SupportedSchemaVersions()`, `ClassifySchemaVersion(kind, candidate)` (`supported`, `unsupported_major`, `unsupported_minor`, `unknown_kind`), and `ValidateSchemaVersion(kind, candidate)`. The source-local projector validates every core fact kind through `ValidateSchemaVersion`; out-of-tree component kinds classify as `unknown_kind` and pass through.

```bash
eshu component schema-versions                                         # all core fact kinds
eshu component schema-versions --json
eshu component schema-versions --check terraform_state_resource=2.0.0  # exits non-zero if unsupported
```

### Migration, DDL, and Consumer Rules

- **In-store migration:** Dual-read during operator-visible migrations; never silently reinterpret stored facts; `source_confidence=unknown` is compatibility debt requiring re-emission or explicit migration.
- **DDL ownership:** Core owns durable-store DDL; collectors/components never run arbitrary database migrations.
- **Consumer compatibility:** New component families must declare reducer/query consumer contracts; unknown kinds are stored as provenance only, never presented as active truth.
- **Test coverage:** Cover accepted versions, rejected majors, unaccepted minors, manifest mismatches, undeclared emitted kinds, namespace collisions, and stored-fact migration/rollback.

## Registry v1.1 and Code-First Fact-Family Contracts

Typed Go declarations are the build-time source of truth: declare families beside fact definitions with `contract.Declare(contract.Family{...})` (`go/internal/facts/contract`) and reducer consumers beside reducers with `contract.Bind(contract.Binding{...})`. Static `go/parser` scanning (`go/cmd/fact-kind-registry`, `scripts/generate-fact-kind-registry.sh`) never compiles or runs package init and deterministically regenerates:

- `specs/fact-kind-registry.v1.yaml` (v1.1 compact registry — do not edit by hand)
- `specs/fact-kind-registry-contracts.d/{families,kinds,bindings}/...`
- `go/internal/facts/fact_kind_registry.generated.go` and `go/internal/facts/FACT_KIND_REGISTRIES.md`

Additive v1.1 registry fields (family defaults + `*_overrides` per kind):

| Field | Contract |
| --- | --- |
| `payload_schema` | Clean forward-slash canonical path under `github.com/eshu-hq/eshu-sdk/factschema/schema/` to a real JSON Schema file in the pinned `eshu-sdk/factschema` module (traversal rejected before filesystem lookup). |
| `deprecated_in` / `removed_in` | Canonical `MAJOR.MINOR.PATCH` semver (`removed_in` requires `deprecated_in`). Informational for schema-diff warnings; does not alter runtime admission. |
| `admission_exempt` | Family-level bool for legacy version-less kinds (`file`, `repository`) so `payload_schema` is recorded and the kind is reserved without enrolling in mandatory `schema_version` admission (`schema_version` must be blank). |

Producer authority modes record existing authority only (`core_owned` or `core_issued_grant`); declarations never create grants. Kinds without a reducer consumer must set a `Disposition` (`read_only`, `projector_only`, `collector_only`, or `unconsumed`), `NoReducerReason`, and falsifiable `NoReducerEvidence`. Run `bash scripts/generate-fact-kind-registry.sh` and `bash scripts/verify-fact-kind-registry.sh` and commit declarations plus all generated outputs together.

## Reducer Guarantees for Collectors

These guarantees document current runtime behavior so collector authors do not have to read reducer source:

1. **Delivery is at-least-once:** Restarts, retries, and duplicate claim replays can deliver the same fact multiple times. Emitters must converge idempotently on `stable_fact_key` within `(scope, generation)`.
2. **No ordering across fact kinds:** Collectors must never assume one fact kind projects before, after, or atomically with another. Internal `(conflict_domain, conflict_key)` write serialization is an implementation detail, not an ordering contract.
3. **Generation supersession stops reads, not storage:** When a newer generation activates, superseded rows stop contributing to graph truth immediately, while deletion is deferred to `retention.Runner` (`PruneSupersededGenerations`) in bounded batches per count/age/batch policy. Identical-truth superseded generations (same scope, non-empty `source_commit_sha`, `is_delta`, and `COALESCE` freshness hint as a newer generation, past the soft age floor) are prunable past the count window while keeping the newest copy per batch and respecting uncovered writers.
4. **Unknown fact kinds are stored but unconsumed:** Unregistered kinds (`unknown_kind`) are admitted and stored as provenance-only without error until a consumer contract exists.
5. **Dead letters are visible without DB access:** Terminal failures carry a durable `TriageClass` (`input_invalid`, `dependency_unavailable`, `resource_exhausted`, `timeout`, `retry_exhausted`, `projection_bug`) and replay disposition (`retryable`, `non_retryable`, `manual_review`), surfaced via [Status and Admin](http-api/status-admin.md) (`dead_letters` totals, per-domain counts/ages, newest failure) and `POST /api/v0/admin/dead-letters/query`.

## Related Docs

- [Fact Envelope Reference](fact-envelope-reference.md)
- [Component Package Manager](component-package-manager.md)
- [Plugin Trust Model and Component Producer Grants](plugin-trust-model.md)
- [Collector Authoring](../guides/collector-authoring.md)
- [Contract System v1 Design](https://github.com/eshu-hq/eshu/blob/main/docs/internal/design/contract-system-v1.md)
