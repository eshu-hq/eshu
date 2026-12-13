# Admin Provider Config

Administration for external identity providers: listing, detail, and
revision history (`ReadHandler`); create, update, revert, enable, disable,
and connection testing (`MutationHandler`).

Every route requires all-scope admin authentication. Secrets stay inside
the store boundary — responses and audit events carry presence flags, never
values. Providers managed by the environment are read-only. Shared audit
glue lives in the sibling `audit` package.

Write validation: the URLs the server itself later fetches — OIDC
`issuer`, SAML `metadata_url` (when set), GitHub `base_url`/`api_base_url`
(when set) — must be https with a host and no userinfo or fragment.
Validation errors name the field and rule only, never the submitted value.

Branding (#12774): create and update accept an optional `display_label` and
`brand_preset`, validated by `go/internal/authbrand` (label at most 64 runes,
no angle brackets or control characters; preset one of `github`, `okta`,
`oidc`, `saml` and compatible with the provider kind). On update an omitted
field keeps the stored value, a value replaces it, and an empty string clears
it. Branding lives on the provider row, so a revision revert does not roll it
back. Errors never echo the submitted value. Detail reads emit the two fields
only when set.
