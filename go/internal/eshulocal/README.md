# Eshu Local

## Purpose

`eshulocal` implements the filesystem contract for the local Eshu service. It
owns workspace-root resolution, the
`${ESHU_HOME}/local/workspaces/<id>/` directory layout, the `owner.lock` flock
protocol, the `owner.json` record, VERSION file management, and embedded
Postgres lifecycle. The layout spec lives in
`docs/public/reference/local-data-root-spec.md`; the startup admission order is
defined in `docs/public/reference/local-host-lifecycle.md`.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["eshu binary\nlocal mode startup"] --> B["BuildLayout\nresolve workspace + home"]
  B --> C["PrepareWorkspace\nlock → version → reclaim"]
  C --> D["StartEmbeddedPostgres\nUnix only"]
  D --> E["Postgres DSN\nhanded to storage layer"]
```

`eshulocal` is used exclusively for local developer-laptop profiles
(`local_lightweight`, `local_authoritative`). Deployed service runtimes never
call this package.

## Ownership boundary

This package owns:

- workspace-root resolution (`ResolveWorkspaceRoot`, `ResolveHomeDir`)
- stable workspace ID derivation (`WorkspaceID`)
- filesystem layout (`BuildLayout`, `Layout`)
- the `owner.lock` flock protocol (`AcquireOwnerLock`, `OwnerLock`,
  `ErrWorkspaceOwned`)
- the `owner.json` record (`OwnerRecord`, `ReadOwnerRecord`, `WriteOwnerRecord`)
- VERSION file lifecycle (`EnsureLayoutVersion`, `ReadLayoutVersion`,
  `WriteLayoutVersion`, `ErrIncompatibleLayoutVersion`,
  `ErrIncompatiblePostgresVersion`)
- startup admission (`PrepareWorkspace`, `StartupDeps`)
- local service reclaim and stale-process detection (`ValidateOrReclaimOwner`,
  `ReclaimDeps`, `DefaultReclaimDeps`, `ProcessAlive`, `SocketHealthy`,
  `StopEmbeddedPostgres`)
- embedded Postgres lifecycle on Unix (`ManagedPostgres`, `StartEmbeddedPostgres`,
  `PostgresDSN`, `LocalQueryProfile`), including ownerless live-Postgres
  recovery from the workspace `postmaster.pid`

This package never touches the durable graph backend, Postgres schema, work
queue, or any shared service state.

## Platform split

Three sets of files implement platform-specific behavior behind `//go:build`
tags:

| Symbol group | Unix (`!windows`) | Windows stub |
| --- | --- | --- |
| `OwnerLock`, `AcquireOwnerLock` | `owner_lock_unix.go` — `unix.Flock` LOCK_EX\|LOCK_NB | `owner_lock_windows.go` — returns error |
| `ManagedPostgres`, `StartEmbeddedPostgres`, `PostgresDSN` | `postgres_unix.go` — real embedded Postgres | `postgres_windows.go` — returns error |
| `ProcessAlive`, `SocketHealthy`, `StopEmbeddedPostgres`, `DefaultReclaimDeps` | `health_unix.go` — `unix.Kill`, TCP/Unix dial, `pg_ctl` | `health_windows.go` — TCP dial for `tcp://` `SocketHealthy`, stubs otherwise |

The lightweight local runtime is Unix-only. Windows stubs compile cleanly
(`SocketHealthy` dials `"tcp://"` endpoints; lock, start, and stop stubs return
errors).

## Exported surface

See `doc.go` for the godoc contract.

Layout:

- `Layout` — path bundle for one workspace: `HomeDir`, `WorkspaceRoot`,
  `WorkspaceID`, `RootDir`, `VersionPath`, `OwnerLockPath`, `OwnerRecordPath`,
  `GraphDir`, `PostgresDir`, `LogsDir`, `CacheDir`.
- `ResolveHomeDir(getenv, userHomeDir, goos)` — resolves the Eshu home root;
  respects ESHU_HOME override and per-OS defaults.
- `ResolveWorkspaceRoot(startPath, explicitRoot)` — walks ancestors for
  `.eshu.yaml`, then `.git`; falls back to `startPath`.
- `WorkspaceID(workspaceRoot)` — SHA-256 of the normalized absolute path (20
  bytes, hex); case-insensitive filesystems lowercase before hashing.
- `BuildLayout(getenv, userHomeDir, goos, workspaceRoot)` — composes the full
  `Layout` value from `ResolveHomeDir` and `WorkspaceID`.

Owner lock:

- `OwnerLock`, `AcquireOwnerLock(path)`, `OwnerLock.Close()`,
  `ErrWorkspaceOwned` — non-blocking exclusive flock (Unix); stub on Windows.

Owner record:

- `OwnerRecord` — JSON-encoded workspace metadata: PID, started-at timestamp,
  hostname, workspace ID, version, socket path, and per-backend Postgres and
  graph fields.
- `ReadOwnerRecord(path)`, `WriteOwnerRecord(path, record)` — read and atomic
  write (temp-file + rename).

Version:

- `EnsureLayoutVersion(layout, currentVersion)` — creates layout directories,
  validates or writes the VERSION file; returns `ErrIncompatibleLayoutVersion`
  when the version does not match.
- `ReadLayoutVersion(path)`, `WriteLayoutVersion(path, version)` — atomic read
  and write.

Startup admission:

- `StartupDeps` — dependency struct for startup injection points.
- `PrepareWorkspace(layout, currentVersion, deps)` — admission sequence: acquire
  lock, validate version, validate or reclaim the local service record.

Reclaim:

- `ReclaimDeps` — injected health check functions for reclaim decisions.
- `ValidateOrReclaimOwner(layout, currentVersion, deps)` — checks PID and socket
  liveness before removing a stale `owner.json`. Assumes caller holds
  `owner.lock`.
- `DefaultReclaimDeps()` — returns production reclaim probes for Unix; Windows
  stub returns placeholder deps.
- `ProcessAlive(pid)`, `SocketHealthy(endpoint)`, `StopEmbeddedPostgres(dataDir)` —
  Unix: `unix.Kill` signal-0, TCP-or-Unix-socket dial, `pg_ctl fast stop`.
  Windows: stubs (TCP dial only for `SocketHealthy`). `SocketHealthy` dials
  `"tcp"` for `"tcp://…"` endpoints and `"unix"` for anything else, so legacy
  Unix owner records and the graph daemon socket keep working. `StopEmbeddedPostgres`
  resolves `pg_ctl` from the legacy `<PostgresDir>/binaries` checkout, then the
  v2 download cache (`<layoutRoot>/cache/embedded-postgres/<entry>/<asset>/bin/pg_ctl`,
  gated on a sibling `.complete` marker and a `PG_VERSION` major match), then `PATH`.
- `ErrWorkspaceOwnerActive`, `ErrEmbeddedPostgresActive`, `ErrGraphBackendActive`,
  `ErrInvalidOwnerRecord` — typed errors for reclaim failure modes.

Embedded Postgres (Unix only, upstream v2):

- `ManagedPostgres` — runtime handle: `DSN`, `Port`, `DataDir`, `SocketPath`
  (`"tcp://127.0.0.1:<port>"`), `PID`, `CtlPath` (resolved from
  `Info().BinariesDir` after start, used only as a stop fallback). `SocketDir`
  stays as a legacy record field but is always empty: v2 pins loopback TCP and
  rejects socket-directory lifecycle keys. `Close()` calls `runtime.Close()`
  first (tearing down v2's supervisor, `data.embedded-postgres.lock`, and
  workdir), falling back to `pg_ctl` when `runtime.Close()` fails or no runtime
  is held; the `LogsDir/postgres.log` file closes only after `runtime.Close()`
  finishes, because v2 writes its redacted 32 KiB tail to the logger at Close
  time.
- `StartEmbeddedPostgres(ctx, layout)` — starts the embedded Postgres 18
  instance, first stops an ownerless live workspace Postgres proven by
  `postmaster.pid`, PID liveness, socket health, and a Postgres protocol ping,
  checks an existing `<dataDir>/PG_VERSION` before startup and fails with
  `ErrIncompatiblePostgresVersion` (naming `dataDir` with manual reset guidance,
  never auto-deleting or running `pg_upgrade`) when it is not PostgreSQL 18,
  then starts v2 with `Port(0)` (v2 allocates the port and retries bind
  conflicts natively), waits for a successful ping, and reads the postmaster
  PID. The start timeout is 2 minutes to cover first-run Postgres bundle and
  supervisor downloads; the stop timeout stays 10 seconds. Returns an error on
  Windows.
- `PostgresDSN(host, port)` — builds the loopback TCP connection string.
- `LocalQueryProfile()` — returns `"local_lightweight"`.

## Dependencies

Standard library only for cross-platform files. Platform-specific files pull in:

- `golang.org/x/sys/unix` — flock and `Kill` on Unix
- `github.com/fergusstrange/embedded-postgres/v2 v2.0.1` — Postgres binary
  lifecycle on Unix, required directly with no `replace` directive. v2 pins
  PostgreSQL 18.6.1 and acquires the bundle through its default
  `DownloadProvider` (pinned-SHA manifest from
  `theseus-rs/postgresql-binaries`); the companion supervisor binary is
  released from `fergusstrange/embedded-postgres` with an upstream
  `checksums.txt`. `EP_SUPERVISOR` or the `Offline` provider escape hatch covers
  air-gapped builds. There is no `lib/pq` anywhere in the graph.
- `github.com/jackc/pgx/v5/stdlib` — ping after Postgres start on Unix

No internal-package imports. This package is a leaf in the dependency graph.

## Telemetry

None. The startup and reclaim paths do not emit metrics or spans.

## Gotchas / invariants

- `WorkspaceID` is derived from the symlink-resolved absolute path. Two checkouts
  at different absolute paths produce different IDs even when they point to the
  same files.
- `AcquireOwnerLock` is non-blocking (`LOCK_NB`). If another process holds the
  lock, it returns `ErrWorkspaceOwned` immediately — it does not wait.
- `PrepareWorkspace` releases the lock on any failure after acquisition. Do not
  hold the returned `*OwnerLock` longer than the process lifespan.
- `ValidateOrReclaimOwner` assumes the caller already holds `owner.lock`. Calling
  it without the lock creates a TOCTOU window between PID check and `owner.json`
  removal.
- Both `WriteOwnerRecord` and `WriteLayoutVersion` use temp-file-plus-rename for
  atomic writes and `Chmod(0o600)` plus `Sync()` before rename. Do not replace
  these with a direct `os.WriteFile` call.
- Legacy Unix-socket owner records keep working: `SocketHealthy` dials
  `"unix"` for any endpoint without the `"tcp://"` prefix, and
  `readPostmasterLockFile` still resolves a set socket-directory line to the
  `.s.PGSQL.<port>` rendezvous path. New records carry no socket directory.
- `StartEmbeddedPostgres` only reclaims an ownerless `postmaster.pid` after the
  caller has already acquired `owner.lock` through `PrepareWorkspace`. The
  reclaim path requires the lock-file PID to be alive, the lock-file socket to
  accept connections, and the recorded port to answer as Postgres before
  running `pg_ctl stop`. An empty socket-directory line with a valid port is a
  v2 TCP postmaster, not a missing lock.
- The live server log is the v2 workdir file (`<PostgresDir>/runtime/<child>/postgres.log`).
  `LogsDir/postgres.log` receives only the redacted 32 KiB tail, written when
  `ManagedPostgres.Close()` runs `runtime.Close()` — never close it earlier,
  or Close fails with a joined "file already closed" error. Clean `Close()`
  removes only its own `embedded-postgres-*` child; crash-abandoned children
  under `<PostgresDir>/runtime/` (`0600`) remain untouched across restarts until
  a `local_authoritative` reset or manual cleanup.
- Fresh clusters init with locale C and encoding UTF8; existing clusters are
  reused as-is once `PG_VERSION` exists (a major mismatch is a hard error, so
  changing `Version` needs a data migration, not just a constant edit).
- Embedded Postgres startup output must not reach the foreground by default;
  the CLI progress panel owns the terminal during `eshu graph start`.
- Layout version is the `local-data-root-spec` version. Bumping it without a
  documented migration breaks existing workspaces that have data in the old
  layout.
- ESHU_HOME overrides the default per-OS home root. Callers should use
  `ResolveHomeDir` rather than constructing the path themselves.
- Windows stubs compile with no local runtime management (`SocketHealthy` dials
  `"tcp://"` endpoints and returns `false` for non-`tcp://` paths; lock, start,
  and stop stubs return errors).

## Related docs

- `docs/public/reference/local-data-root-spec.md` — layout and VERSION spec
- `docs/public/reference/local-host-lifecycle.md` — startup admission order
- `docs/public/reference/local-testing.md`
- `docs/public/architecture.md` — local profile runtime shapes
