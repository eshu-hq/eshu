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
