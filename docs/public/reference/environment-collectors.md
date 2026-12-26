# Collector Legacy Variables

Legacy Go environment variables read by collector and webhook intake paths pending registration in `go/internal/envregistry/`. See [Environment Variables](environment-variables.md) and [Environment Registry](env-registry.md) for the primary configuration surface.

| Variable | Default | Service | Notes |
| --- | --- | --- | --- |
| `ESHU_WEBHOOK_MAX_BODY_BYTES` | `1 MiB` | eshu-webhook | Maximum accepted webhook request body size. |
