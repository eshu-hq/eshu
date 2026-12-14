# authbrand

## Purpose

Decides what an operator may put on the login button of a DB-backed identity
provider, and what the pre-auth page is allowed to show for it (#12774, epic
#12773). A provider carries two optional values: a short `display_label` and a
`brand_preset` icon selector (`github`, `okta`, `oidc`, or `saml`).

## Ownership boundary

Owns the validation of those two values and the derivation of the label and
icon hint returned by `GET /api/v0/auth/providers`. It does not store them
(`go/internal/storage/postgres`), accept them over HTTP
(`go/internal/query/admin/provider/config`), or list providers
(`go/cmd/eshu-local-api` and `go/internal/core/auth`).

## Exported surface

| Identifier | Use |
|---|---|
| `NormalizeDisplayLabel` | Write path. Trims, then rejects over-long text, invalid UTF-8, `<` / `>`, and control or format characters. Empty means "no custom label". |
| `NormalizeBrandPreset` | Write path. Folds case and rejects a preset that does not fit the provider kind (`github` only on GitHub, `saml` only on SAML, `oidc` only on OIDC, `okta` on OIDC or SAML). |
| `DisplayLabel` | Read path. Stored label if it still validates, otherwise the generic protocol label. |
| `IconHint` | Read path. Stored preset if it still fits the kind, otherwise the protocol class. |
| `MaxDisplayLabelRunes` | 64, mirrored by the migration 499 CHECK. |

The read-path functions re-validate what a row holds, so a row edited outside
the admin API cannot push unsafe text onto the anonymous login page.

## Telemetry

None. The package is pure and stateless; the callers own spans and logs.

## Related

- Migration `499_identity_provider_configs_branding.sql`
- `go/internal/query/auth_providers_handler.go` (`AuthProviderItem`)
