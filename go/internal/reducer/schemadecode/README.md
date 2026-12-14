# Reducer schema decode

## Purpose

Turns a stored fact payload into the typed value a reducer handler works with.

A "fact" is one observation the ingester recorded — an AWS resource, a CI run, an
SBOM component. It is stored as an opaque payload plus a fact kind. A decode seam
is the function that reads one kind and hands back a typed struct, or classifies
the payload as undecodable so the pass can skip it and keep going.

## Ownership boundary

This package owns decode seams and nothing else. It does not read from storage,
write to the graph, enqueue work, or decide what a handler does with the value.

It sits below the reducer root and below the domain families, and above
`factdecode`. Families and root reach it; it reaches nothing above itself.

## Exported surface

One hundred exported functions. Ninety-seven are decode seams named
`Decode<Kind>`: each takes a fact envelope and returns the typed value for that
kind, or an error classified as a terminal dead letter.

The other three are not decoders. `CodegraphDecodeQuarantine` and
`ServiceCatalogDecodeQuarantine` collect the quarantined facts a batch produced so
the caller can record them in one write; `FactschemaEnvelope` converts the reducer's internal
`facts.Envelope` into the `factschema.Envelope` the seams decode from.

The reducer root reaches ninety-eight of them through unexported forwarders of
their original lowercase names, in the decode_seam stanzas of `compat_decode.go`. Two more are reached
only from reducer tests. Read the compat files for the authoritative list rather
than relying on a count here — this package is being drained family by family and
any number written down goes stale. `DecodeDocumentationLink` (#12263) is the
exception that has no root forwarder: `reducer/documentation/graphmodel` calls
it directly.

## Dependencies

The per-domain `sdk/go/factschema/*` packages — twenty-one of them — plus
`internal/reducer/factdecode` for `QuarantinedFact` and `NewFactDecodeError`.

That domain-schema import set is the reason these seams are not in `factdecode`.
That package's README carries an import budget which exists to keep domain
schema packages out of the mechanism tier, and twenty-one of them would break it.

## Telemetry

This package emits no signal of its own. A malformed required field routes
through `eshu_dp_reducer_input_invalid_facts_total`, and the reducer pass that
calls a decoder stays covered by `eshu_dp_reducer_executions_total` and
`eshu_dp_reducer_run_duration_seconds`.

Every row for these files in `docs/internal/observability/telemetry-coverage.md`
carries the `No-Observability-Change:` marker naming those signals.

## Gotchas / invariants

**Filenames are a contract.** The payload-usage manifest gate resolves decode
seams by the `factschema_decode*.go` basename and searches the reducer subtree
recursively at any depth (`globFilesRecursive`, #6055 — which replaced a
`filepath.Glob` call that never crossed a `/`). A file keeps its basename when it moves
here. Rename one and its fact kinds silently drop out of the manifest — the gate
reports "no decode seams found" only when it finds a matching file with no seams
in it, so a rename is quieter than that.

The root compatibility stanzas live in `compat_decode.go`, which like the old
`decode_seam_compat*` names avoids the `factschema_decode_*.go` seam glob:
a forwarder file matching that glob fails the gate.

**A decoder is named for its fact kind, not an owner.** Several families consume
the same kind, so do not assume `factschema_decode_cicdrun.go` belongs to the
ci_cd_run family — `DecodeCICDRun` is called from both `ci_cd_run_correlation`
(`ci_cd_run_correlation_decode.go`) and `container_image_identity`
(`container_image_identity_ci_loader.go`, `container_image_identity_typed_evidence.go`,
the family's CI build-provenance evidence).

**Decode failure is quarantined, with one deliberate exception.** A bad payload
is normally quarantined and the pass continues; do not add a decoder that
returns a fatal error by default. The exception is `DecodeOCIRegistryWarning`,
which fails closed: its caller, the container-image-identity retirement
planner in `container_image_identity_retirement.go`, returns the decode error
instead of skipping the fact, because skipping a malformed active warning
would let the planner mistake unknown registry completeness for authoritative
absence and retire images it has no evidence to retire. If a new decoder's
failure could let a caller make the same "unreadable" vs. "nothing here"
mistake and act destructively on it, fail closed the same way and say why at
the seam.

## Related docs

- [Telemetry coverage](../../../../docs/internal/observability/telemetry-coverage.md)
- `../factdecode/README.md` — the quarantine and decode-error mechanism below this package
