# gitsatellite

## Purpose

`go/internal/collector/gitsatellite` is Eshu core's pure-Go host client for the
out-of-tree `eshu-collector-git-satellite` binary over the
`collector-sdk/v1alpha4` NDJSON streaming wire protocol.

It isolates all tree-sitter/CGO parsing, content redaction, and Git repository
fact generation inside the satellite process so every Eshu core binary builds
pure-Go (`CGO_ENABLED=0`) with zero `internal/parser`, `tree-sitter`, or
`runtime/cgo` dependencies.

## Contract

- **Binary resolution**: `ResolveBinaryPath` reads
  `ESHU_COLLECTOR_GIT_SATELLITE_BINARY` and defaults to
  `/usr/local/bin/eshu-collector-git-satellite`.
- **Fail-closed readiness**: `Client.VerifyReadiness(ctx)` runs
  `<binary> version --json` and rejects any satellite whose `protocol_version`
  is not `collector-sdk/v1alpha4` or whose `content_policy_digest` differs from
  `contentpolicy.DefaultContentStorePathPatternDigest`.
- **Streaming collection**: `Client.StreamRepository(ctx, req)` spawns
  `<binary> collect`, sends one JSON `collector.Request` over stdin (including
  optional credentials and W3C `traceparent`/`tracestate`), validates every
  fact and status frame incrementally through `collector.StreamValidator` and
  `stream.ReadOptions.ExpectedClaim`, converts facts via
  `factenvelope.InternalFromSDKFact`, and emits them directly onto
  `collector.CollectedGeneration.Facts` without buffering all facts in memory.
- **Credential safety**: Credentials are written exclusively to stdin JSON,
  never passed on argv or environment variables, and never logged.

## Telemetry

- Starts child span `git.satellite.stream` under the caller's trace context and
  propagates W3C `traceparent`/`tracestate` to the satellite over stdin config.
- Core repository snapshot and fact emission metrics
  (`eshu_dp_repo_snapshot_duration_seconds`, `eshu_dp_repos_snapshotted_total`,
  `eshu_dp_fact_emit_duration_seconds`, `eshu_dp_facts_emitted_total`) remain
  owned and recorded by `go/internal/collector/githost`.

## Verification

```bash
cd go && CGO_ENABLED=0 go test -race -count=1 ./internal/collector/gitsatellite
```
