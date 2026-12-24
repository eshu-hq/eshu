# ask

## Purpose

Serves `POST /api/v0/ask`: the natural-language answer endpoint, with an
SSE stream variant at the same route under `Accept: text/event-stream`. See
`doc.go` for the contract.

## Ownership boundary

Owns the handler, the answer packet assembly (`answer_packet.go`,
`answer_packet_metadata.go`), the substance/runtime guardrails
(`guardrails.go`), and the SSE serving path (`sse.go`). The engine
(`Asker`) is injected — built by `internal/askwiring` for cmd/api and
the MCP satellite. The answer/evidence vocabulary lives in
`internal/query/querycontract`; auth gates live in `internal/query/auth`.

## Layout

- `handler.go` — `Handler`, auth gating, the ask/SSE dispatch, response
  shaping.
- `guardrails.go` — substance, runtime, prose-fallback, and publish-safety
  guardrails.
- `sse.go` — the SSE stream path with validated token deltas.
- `answer_packet.go` — `AnswerPacket` assembly, truth classification.
- `answer_packet_metadata.go` — metadata-driven packet composition plus the
  `Attach*` entry points wired into the impact shim.
- `capability.go` — `Capability` and `Support`, the single declaration of
  the row.

## Dependencies

`internal/query/querycontract` (capability gate, response writers, row
helpers, truth envelope), `internal/query/querycontract/answer`,
`internal/query/querycontract/evidence`, `internal/query/auth` (permission
gates), `internal/answerguardrail`, `internal/ask/{facet,render}`,
`internal/query/metrics` (tests only, the #3381 middleware regression).
The root query package imports this package for aliases only; this package
must never import root.

## Response bounds

`buildAskResponse` caps `limitations` at 50 and `evidence_handles` at 100
after the guardrails run, keeping the leading entries in dispatch order. A cut
appends the `limitations_truncated` or `evidence_handles_truncated` limitation
token so a client can see the response is a bounded subset.

## Telemetry

Unchanged by the #6642 move: engine failures log `ask engine error`
(`err_type=engine_failure`, with SSE and SSE-sync variants) via the
injected logger, defaulting to `slog.Default()` when nil.

An SSE request on a response writer with no `http.Flusher` answers a plain
JSON `500` with the fixed detail
`streaming not supported by this server configuration` before any event-stream
header or engine call. It goes through `tracing.ServerFailureEnvelope` with the
`errSSEFlushUnsupported` sentinel, so the request span gets status Error and
one `exception` event (#7674). The sentinel is never a cancel, so this step
never answers `499`.
