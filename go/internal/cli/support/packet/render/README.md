# Investigation Packet Render HTTP

This package serves `POST /api/v0/investigation/packet/render` as a stateless
leaf handler over client-supplied investigation packets.

## Ownership

Owns `Route`, `MaxBodyBytes`, `Request`, `Mount`, and `ServeHTTP` for rendering an
already-fetched `packet.InvestigationEvidencePacket` to JSON, Markdown, or
HTML. `internal/cli/support` delegates its render endpoint here (and a
follow-up `go/coreserve` PR will re-export `Mount`) so `core-api`,
`eshu-local-api`, and future `go/coreserve` callers share one implementation
without pulling the heavier CLI-support packages (`answerquality`,
`reportbundle`, `serviceintel`) into consumers that only mount packet
rendering.

## Dependencies

- Standard library (`encoding/json`, `errors`, `fmt`, `io`, `net/http`).
- `internal/query/querycontract` — error envelope writer (`WriteErrorEnvelope`).
- `internal/query/querycontract/packet` — packet contract types, format parser,
  and renderer.

`TestImportClosureAllowsOnlyStdlibAndPacketContract` pins this dependency
boundary.

## Telemetry

None per handler. Callers inherit request duration/error metrics and auth from
the outer mux and middleware they mount `Route` on.

## Gotchas / invariants

- Bounded body (`MaxBodyBytes`, 1 MiB); oversize fails closed with `413` before
  completing decode.
- Strict single-JSON-object decode with `DisallowUnknownFields`; empty bodies,
  malformed JSON, unknown fields, and trailing JSON values fail with `400`.
- `packet.packet_id` is required so an empty request fails with `400` instead of
  rendering a blank packet.
- Success responses return raw rendered bytes with the format's `Content-Type`
  (`application/json; charset=utf-8`, `text/markdown; charset=utf-8`, or
  `text/html; charset=utf-8`), never a `{data, truth, error}` envelope.
