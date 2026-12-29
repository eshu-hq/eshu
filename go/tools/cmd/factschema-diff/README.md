# factschema-diff

## Purpose

Diffs the generated JSON Schemas from
`github.com/eshu-hq/eshu-sdk/factschema/schema` against a baseline and fails
the build when a schema broke compatibility without a corresponding major
version bump. This is the "`buf breaking` equivalent for this stack" named in
[Contract System v1 §6, enforcement gate 1](../../../../docs/internal/design/contract-system-v1.md#6-enforcement-gates).

## Ownership boundary

This command owns only schema-vs-schema structural diffing. It does not own
payload struct definitions (`github.com/eshu-hq/eshu-sdk/factschema`), the
schema generator (`eshu-hq/eshu-sdk`), reducer decode behavior, or the
reverse-direction payload-usage manifest gate.

## Baseline resolution

Default mode (when `-schema-dir` and `-base-schema-dir` are omitted) parses
`github.com/eshu-hq/eshu-sdk/factschema` from `go/go.mod` at `-base-ref`
(default: the merge-base of `HEAD` against `origin/main`) and HEAD:

- Fails closed if either `go/go.mod` contains a `replace` directive for
  `github.com/eshu-hq/eshu-sdk/factschema`, omits the requirement, or fails
  module download.
- Prints the pinned version with `0 diffs` and exits 0 when both sides pin the
  same version.
- Downloads both versions explicitly with `go mod download -json` and diffs
  their `schema/` directories when the pinned version changed.

Two additional modes support tests and local inspection:

- `-base-schema-dir <dir> -schema-dir <dir>` compares two schema directories
  directly on disk using the same union and breaking-change checks.
- `-schema-dir <dir> [-base-ref <ref>]` diffs files in `-schema-dir` against
  the same relative path at `-base-ref`. A schema file with **no counterpart**
  at the baseline ref (a brand-new fact kind) is **not** a break — it passes
  unconditionally.

## Breaking-change rule

Mirrors Contract System v1 §5's versioning policy: "Major = remove/rename
key, narrow a type, change stable-key derivation, change meaning" and §6.1's
"removed, renamed, or narrowed field" — field, not just required field. The
factschema schemas set `additionalProperties: false`, so a payload carrying
an undeclared property is rejected; that makes removing ANY declared field a
real break. This gate checks the parts of the rule a JSON Schema diff can
express structurally:

- **`removed_required_field`** — a field required in the baseline is absent
  from the current schema's `properties`. A required-field rename surfaces
  identically (the old name is both removed from `properties` and removed
  from `required`).
- **`removed_field`** — an OPTIONAL field present in the baseline is absent
  from the current schema's `properties`, when the baseline is fail-closed
  (`additionalProperties: false`). A collector still emitting the dropped
  field now produces a schema-invalid payload (an `input_invalid` dead letter
  per §3.2), even though the field was never required. An optional-field
  rename surfaces here on the old name. When the baseline is an OPEN schema
  (`additionalProperties` not `false`), removing an optional field is not
  flagged — the open schema still accepts the field.
- **`narrowed_type`** — a field gained an `enum` constraint where none
  existed, its `enum` set shrank, or its declared `type` changed to a
  different type. This recurses into a map value schema
  (`additionalProperties`) and array element schema (`items`), so
  `tags: map[string]string -> map[string]int` or `zones: []string -> []int`
  is caught even though the top-level `type` (`object` / `array`) is
  unchanged.
- **`widened_required`** — a field that was optional in the baseline (present
  in `properties`, absent from `required`) became required in the current
  schema. This breaks any collector that never emitted the field.
- **`added_required_field`** — a brand-new field (absent from the baseline
  `properties` entirely) was added to the current schema's `required` set.
  Existing collectors that never emitted it now fail validation.
- **`removed_schema`** — an entire schema file present at the baseline ref is
  absent from the current working tree. Deleting a fact-kind payload contract
  breaks every consumer of that kind. The gate enumerates the **union** of
  baseline and current schema files (`git ls-tree` at the baseline plus the
  working tree) so a deletion cannot slip through by leaving the current set
  empty.

Every violation is suppressed when the current schema's title version marker
(`"... (schema version N)"`) took a major bump relative to the baseline's
marker, or when the baseline had no parseable marker (a schema's first
appearance under the versioned-title convention).

Additive optional fields — a new property that leaves every existing
required field, type, and name unchanged — are never flagged.

## Exported surface

This is a command package, invoked via `scripts/verify-factschema-diff.sh`
(wired into `make pre-pr` through `specs/ci-gates.v1.yaml`'s
`factschema-diff` gate) or directly:

```bash
cd go/tools && go run ./cmd/factschema-diff -repo-root ../.. -base-ref <ref>
```

Run `go run ./cmd/factschema-diff -help` for the full flag reference.

## Dependencies

Standard library (`encoding/json`, `os/exec` for `git` and `go mod download`,
`flag`) plus `golang.org/x/mod/modfile` to parse `go/go.mod`. Does not import
`github.com/eshu-hq/eshu-sdk/factschema` or any `go/internal/...` package.

## Telemetry

No runtime telemetry. This command runs only in local and CI generation/gate
contexts, never in a deployed Eshu process.

## Gotchas / invariants

- Default mode checks `HEAD`'s working-tree `go/go.mod` against `-base-ref`'s
  committed `go/go.mod`. Any `replace` directive targeting
  `github.com/eshu-hq/eshu-sdk/factschema` fails closed.
- `git merge-base HEAD origin/main` requires `origin/main` to be fetched
  locally (the standard state in a CI checkout and any repo clone that has
  run `git fetch`). Pass `-base-ref` explicitly to bypass merge-base
  resolution entirely (for example in a shallow or detached-HEAD context).
- Only `*.schema.json` files directly under each `schema/` directory are
  compared.

## Related docs

- [Contract System v1](../../../../docs/internal/design/contract-system-v1.md)
