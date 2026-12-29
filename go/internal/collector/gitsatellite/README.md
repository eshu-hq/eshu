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

- **Binary resolution**: `ResolveBinaryPath` checks
  `ESHU_COLLECTOR_GIT_SATELLITE_BINARY` first; when unset or blank, it prefers
  `/usr/local/bin/eshu-collector-git-satellite` if present on disk, then falls
  back to `PATH` lookup for `eshu-collector-git-satellite`, and finally returns
  `/usr/local/bin/eshu-collector-git-satellite` so readiness fails closed.
- **Fail-closed readiness & capabilities**: `Client.VerifyReadiness(ctx)` runs
  `<binary> version --json`, rejects any satellite whose `protocol_version` is
  not `collector-sdk/v1alpha4` or whose `content_policy_digest` differs from
  `contentpolicy.DefaultContentStorePathPatternDigest`, and parses optional
  `capabilities` (`VersionInfo.HasCapability(CapabilityIncrementalDelta)`).
- **Streaming collection**: `Client.StreamRepository(ctx, req)` spawns
  `<binary> collect`, sends one JSON `collector.Request` over stdin (including
  `delta_incremental`, `repos_dir` for `.eshu-prescan-cache` reuse, optional
  credentials, and W3C `traceparent`/`tracestate`), validates every
  fact and status frame incrementally through `collector.StreamValidator` and
  `stream.ReadOptions.ExpectedClaim`, aborts fail-closed with
  `ErrMissingDeltaIncremental` when `req.DeltaIncremental` is true and a
  streamed `repository` fact has `delta_generation == true` without
  `delta_incremental == true`, converts facts via
  `factenvelope.InternalFromSDKFact`, and emits them directly onto
  `collector.CollectedGeneration.Facts` without buffering all facts in memory.
- **Credential and environment safety**: Both `VerifyReadiness` and
  `StreamRepository` (and sibling satellite callers such as `replay/parserfixture`)
  spawn the satellite with `AllowedChildEnv` as an explicit allowlisted `cmd.Env`
  (forwarding only safe operational variables such as `PATH`, `HOME`, `TMPDIR`,
  `TZ`, proxy/TLS settings, `OTEL_*`, `ESHU_LOG_*`, `SCIP_*`, Go cache vars,
  and non-secret `ESHU_COLLECTOR_GIT_SATELLITE_*` tuning) and never forward
  parent secrets (`ESHU_GIT_TOKEN`, `GITHUB_TOKEN`, `GITLAB_TOKEN`,
  `ESHU_GITHUB_APP_*`, `ESHU_POSTGRES_*`, `ESHU_NEO4J_*`, `DATABASE_URL`).
  When invoked by `go/internal/collector/githost`, the host syncs and prepares
  a local `repo_path` workspace first, so no remote clone credentials are
  needed by the satellite. Callers that request satellite-managed remote clones
  pass `CollectRequest.Credentials` exclusively via stdin JSON (never argv,
  never env, never logged), and captured satellite stderr passes through
  `SanitizeStderr` to redact URL userinfo and token-like patterns (the whole
  text is redacted first, then cut to a head plus a larger tail joined by a
  `… [N bytes truncated] …` marker; error details use a 1024-byte budget; the
  capture keeps about 4 KiB of head and 12 KiB of rolling tail, stored as
  whole redacted lines) before
  inclusion in errors.

## Telemetry

- Starts child span `git.satellite.stream` under the caller's trace context and
  propagates W3C `traceparent`/`tracestate` to the satellite over stdin config.
- Core repository snapshot and fact emission metrics
  (`eshu_dp_repo_snapshot_duration_seconds`, `eshu_dp_repos_snapshotted_total`,
  `eshu_dp_fact_emit_duration_seconds`, `eshu_dp_facts_emitted_total`) remain
  owned and recorded by `go/internal/collector/githost`.

## Verification

```bash
cd go && CGO_ENABLED=0 go test -count=1 ./internal/collector/gitsatellite
cd go && go test -race -count=1 ./internal/collector/gitsatellite
```
