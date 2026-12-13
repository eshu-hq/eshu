# Supply-Chain Read-Model Query Package

Serves bounded, cursor-paged HTTP endpoints over the migration 497 supply-chain
current-state Postgres read models:

- `GET /api/v0/supply-chain/sbom-components` (`sbom_components_current`)
- `GET /api/v0/supply-chain/code-scanning/alerts` (`security_scanning_alerts_current`, `alert_kind = 'code_scanning'`)
- `GET /api/v0/supply-chain/secret-scanning/alerts` (`security_scanning_alerts_current`, `alert_kind = 'secret_scanning'`)

Also provides `PostureEnricher`, which attaches bounded supply-chain and
security posture summaries (Dependabot reconciliations, code scanning alerts,
metadata-only secret scanning alerts, KEV/reachable CVE impact, and SBOM
package dependencies) onto `get_service_story`.

## Security Invariant

Secret-scanning responses and service-story summaries are strictly
metadata-only: raw secrets, matched snippets, SARIF messages, and free-text
dismissal comments are never selected or serialized.
