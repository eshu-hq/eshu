# Graph capture

`capture` persists Neo4j statement recordings used by the blocking
statement-coverage (#6783) and writer-coverage (#7212) golden-corpus gates.

## Where this fits

```mermaid
flowchart LR
  S["replay tiers\n(bootstrap-index, projector,\nreducer, api, mcp-server)"] --> W["capture.Session\n(WrapExecutor / WrapGraphQuery)"]
  W --> J["JSONL recordings\n(ESHU_DIFFERENTIAL_CAPTURE_DIR)"]
  J --> G["golden-corpus-gate\n(statement-coverage, writer-coverage)"]
```

Capture is env-gated (`ESHU_DIFFERENTIAL_CAPTURE=1` plus
`ESHU_DIFFERENTIAL_CAPTURE_DIR`): without the flag every decorator is a
passthrough, so normal runs pay one env read at startup and nothing per
statement. A set flag without a directory fails closed at startup instead
of running a replay that records nothing.

Recording is bounded (#12106): the session recorder streams to the sink
without retaining records in memory, and each recording file stops at
`DefaultMaxRecordingBytes` (256 MiB, far above a golden-corpus replay)
with `ErrRecordingTooLarge` instead of filling the disk.

## Internal structure

```text
capture/
  doc.go      — package contract
  sink.go     — JSONL sink plus directory loader for Neo4j recordings
  decorate.go — Session: env-gated recorder plus sink binding for
                the read and write seams
```

## Ownership boundary

`capture` owns Neo4j recording persistence and seam decoration. It does not own
statement fingerprinting, row digests, or the seam decorators — those live in
`backendconformance` (`differential.go`, `differential_recorder.go`) — and it
does not own the replay, the gate phases, or the CI job, which live in
`cmd/golden-corpus-gate`, `scripts/verify-golden-corpus-gate.sh`, and
`.github/workflows/golden-corpus-gate.yml`.

## Exported surface

- `Session` — `Open(getenv, binary)` starts a session (nil when off);
  `Reader`/`Writer` decorate the seams; `Close` flushes to the sink.
- `OpenDir` / `LoadDir` — JSONL sink and loader; non-Neo4j backends fail on
  both sides. `OpenDirWithMaxBytes` sets an explicit recording byte cap;
  `OpenDir` uses `DefaultMaxRecordingBytes`, and a record that would cross
  the cap fails with `ErrRecordingTooLarge` without being written.

## Telemetry

No metrics or spans: recording stays observable-neutral per statement so
the replay under test behaves exactly as it does without capture, and
gate outcomes surface through the existing B-7 gate reporting. The one
exception is operator safety logging (#12106): an enabled session logs a
startup warning (statement text and bound parameters are being recorded,
the directory, and the byte cap), and the first streaming append failure
logs an error as it happens. `OpenWithLogger` routes both through the
shell's logger; `Open` uses `slog.Default`.
