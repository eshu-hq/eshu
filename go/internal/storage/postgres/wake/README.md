# Postgres Work-Wake (`internal/storage/postgres/wake`)

Reusable PostgreSQL `LISTEN`/`NOTIFY` push-wake package for Eshu projector and reducer work queues (#11941).

## Contract

- **Dedicated unpooled connection**: `WorkWakeListener` dials one unpooled `*pgx.Conn` directly against the Postgres writer DSN. It never consumes a slot from `*sql.DB`.
- **Bounded channels (`< 63` bytes)**:
  - `eshu_work_wake_projector` — projector stage work items.
  - `eshu_work_wake_reducer_all` — all-domains reducer lanes.
  - `eshu_work_wake_reducer_any` — domain-filtered reducer lanes for domain-agnostic wakes (`ReopenSucceeded`, `wakeWaitingByKey`).
  - `eshu_work_wake_r_<domain>` — per-domain reducer lanes (deterministically SHA-256-suffixed to 62 bytes if the sanitized name would reach 63 bytes).
- **Coalesced wake signal**: `Wake()` returns a `<-chan struct{}` backed by a size-1 buffered channel so bursts coalesce without blocking the listener loop.
- **Transactional atomic delivery**: `Notify` / `NotifyProjector` / `NotifyReducerDomains` emit coalesced `SELECT pg_notify($1, '')` inside the caller's transaction (at most once per distinct channel per transaction via `WithTxCoalescer`), so notifications deliver on commit only and stay silent on rollback.
- **Reconnect and fallback**: On connection drop or `pg_terminate_backend`, `WorkWakeListener` reconnects with bounded exponential backoff, records `eshu_dp_work_wake_reconnects_total`, and immediately signals `Wake()` so missed notifications trigger a prompt claim check. Callers pair `Wake()` with a configurable 2s–5s fallback poll (`DefaultFallbackPollInterval = 3s`).

## Telemetry

- `eshu_dp_work_wake_notifications_total{stage="projector|reducer"}` — seeded `0` on the first successful LISTEN, so healthy pods export immediately
- `eshu_dp_work_wake_reconnects_total{stage="projector|reducer"}` — seeded `0` on the first successful LISTEN (`absent` still means disabled or never-connected)
- `eshu_dp_work_wake_fallback_polls_total{stage="projector|reducer"}` — projector idle workers deduplicate safety-net probing to one prober per expiry
