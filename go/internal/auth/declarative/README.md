# Declarative identity providers

This package reconciles operator-declared identity providers into DB-backed
provider configs at API startup. It exists so a GitOps or
infrastructure-as-code deployment can bring GitHub OAuth or Okta (OIDC or
SAML) up on the login page with no Admin UI step, while an unconfigured
deployment stays in local-user mode.

`doc.go` in this directory owns the contract: file format entry points,
fail-closed behavior, and the concurrency domain. This page covers ownership
and operations.

## Ownership and boundaries

| Surface | Owner |
| --- | --- |
| File parsing, validation, desired-state build | This package (`file.go`, `build.go`) |
| Convergence, disable lifecycle, mapping sync, audit emission | This package (`reconcile.go`, `disable.go`) |
| Sealing, row locks, revision storage | `go/internal/storage/postgres` (`IdentitySubjectStore`) |
| Login-button branding rules | `go/internal/authbrand` |
| Startup ordering | `go/cmd/core-api`, `go/cmd/eshu-local-api` wiring |

The package never opens a sealed secret and never imports the HTTP query
tree. The configuration and secret JSON it stores mirror the Admin API write
path exactly, because the login resolvers decode those shapes at sign-in.

## Operations

Set `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE` to a JSON or YAML document and
`ESHU_AUTH_SECRET_ENC_KEY` (or its `_FILE` form) to the deployment
data-encryption key. Secrets live only in the files each entry names, never
inline in the document:

```yaml
providers:
  - provider_config_id: pc_okta_oidc
    provider_kind: oidc
    display_label: Okta
    brand_preset: okta
    issuer: https://idp.example.com/oauth2/default
    client_id: okta-client-id
    client_secret_file: /run/secrets/okta_client_secret
    group_role_mappings:
      - external_group: Eshu Admins
        role_id: owner
```

At each boot the reconciler first applies `enabled: false` entries (see
[Disabling a provider](#disabling-a-provider-enabled-false)), then validates
every enabled entry, ensures each declared tenant slot exists with its built-in role catalog (the
`tenants`/`workspaces` rows the provider FK needs may be missing on a fresh
database in `sso-only` or `disabled` bootstrap mode), then creates missing
providers, moves changed ones to a new revision, enables the desired
revision, converges branding on the provider row, and converges that
provider's group mappings. Revision ids are a DEK-keyed HMAC over the
configuration and secret only — never branding, and never an unkeyed hash a
reader of the Admin API could use to test secret guesses. An unchanged
restart writes nothing: mappings already active are skipped rather than
re-upserted, so their timestamps and admin-set expirations survive. For a
declared provider the file is authoritative for mappings: a mapping that
leaves the file is tombstoned at the next boot, including one an admin added
for that provider. Providers the file does not declare are never touched,
and removing a provider from the file does not delete it; set
`enabled: false` or use the Admin UI to turn it off.

## Disabling a provider (`enabled: false`)

An entry with an explicit `enabled: false` is the incident kill switch
(#12793). It runs first, before any enabled entry is validated, so a broken
sibling entry or a missing data-encryption key cannot hold it back. The
reconciler reads the row by `(tenant_id, provider_config_id)`:

| Row state | Result | Summary | Audit event |
| --- | --- | --- | --- |
| `active` | `DisableProviderConfig` moves it to draft | `Disabled` | `declarative_provider_disabled` |
| draft, tombstoned, or any other status | nothing written | `Skipped` | none |
| absent | nothing written | `Skipped` | none |

The entry needs only `provider_config_id` and `provider_kind`: no `*_file`,
endpoint, or client fields, so the operator can unmount a compromised secret
in the same change. The declared kind is ignored when matching the row, and a
disable never creates a row or a tenant slot. The stored revision, sealed
secret, and mappings stay untouched. Setting the entry back to enabled
reactivates the revision and re-applies branding and mappings. Replicas that
boot at the same moment can each write one audit event, because the store's
disable reports a change on every call; the row state converges either way.

`group_role_mappings` is accepted for `github` and `oidc` entries only. SAML
login resolves access through linked external subjects and tenant
membership roles and never consults `identity_provider_group_role_mappings`,
so a `saml` entry that declares mappings fails validation with an actionable
error. GitHub mapping groups must be `org/team` handles whose org appears in
`allowed_orgs`. Entries that omit `tenant_id` land in the `default` tenant:
keep `ESHU_DEFAULT_TENANT_ID` aligned with that or set `tenant_id` explicitly
in non-default deployments.

## Telemetry

Each wiring site opens an `auth.declarative_reconcile` span. The reconciler
logs a completion line with created, updated, unchanged, disabled, skipped,
and mapping counts, and writes `idp_config_change` governance audit events for
each provider it created, changed, or disabled and for mapping creates and revokes
(including mappings-only edits against an unchanged revision). Secret
values, file contents, and raw group names never appear in either signal.
A disable logs `auth.declarative.provider_disabled`; a no-op logs
`auth.declarative.disable_skipped` with `reason` `not_found` or
`already_inactive`.

## Failure behavior

Startup fails closed, with the field or role to fix named in the error, when:

- the configured file is missing, unparseable, or carries unknown fields;
- a secret or metadata file is missing or empty;
- enabled providers exist but no data-encryption key is configured;
- a mapping names a `role_id` that is not active in the tenant;
- an existing row uses the same `provider_config_id` for a different
  provider kind, or a different id already owns the same provider identity.
