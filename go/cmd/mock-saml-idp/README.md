# mock-saml-idp

## Purpose

`mock-saml-idp` is a minimal, self-contained SAML 2.0 identity provider. It
exists only to give the local and CI browser-auth E2E suites (issue #11889) a
deterministic, credential-free SAML counterparty for the SP-initiated SSO
login flow, so those suites can prove Eshu's `samlauth`/`query` SAML path
end-to-end without a live third-party IdP.

## Ownership boundary

This binary owns exactly two synthetic SAML endpoints and one ephemeral
signing key. It does not own SAML client behavior (that is
`go/internal/query/saml_verifier.go`, `CrewjamSAMLRequestBuilder` and
`CrewjamSAMLVerifier`), provider-config sealing
(`go/internal/samlauth/db_provider_config.go`,
`ResolveSealedProviderConfig`), claim mapping
(`go/internal/samlauth/claims.go`, `NormalizeClaims`), or browser session
issuance (`go/internal/query/saml_handler.go`). It has no SP registry, no
persistence, and no credential check: every AuthnRequest gets the one
identity this process was started with.

## Entry points

- `main` and `run` in `go/cmd/mock-saml-idp/main.go`; single-process binary,
  no subcommands
- `eshu-mock-saml-idp --version` prints the build-time version through
  `buildinfo.PrintVersionFlag` before opening a listener
- `Server.Mux` (`server.go`) mounts the two HTTP handlers:
  `GET /metadata` (crewjam `ServeMetadata`) and `/sso`
  (crewjam `ServeSSO`, reached over HTTP-Redirect or HTTP-POST)

## Configuration

Environment variables read by `configFromEnv` (`main.go`):

| Variable | Required | Default | Purpose |
| --- | --- | --- | --- |
| `MOCK_SAML_ENTITY_ID` | yes | none | This IdP's SAML entity ID. Echoed verbatim into the metadata `EntityID` and the response `Issuer`; both are validated by Eshu's SP against the sealed provider config, so this must be the exact string the provider config expects — it is independent of the reachable address. |
| `MOCK_SAML_BASE_URL` | yes | none | This IdP's own base URL as reachable by both Eshu's SP and this process (trailing slash trimmed). The SSO endpoint is this URL plus `/sso`; Eshu's SP validates the response `Destination` against it, so this must be the exact reachable URL, not a display name. |
| `MOCK_SAML_LISTEN_ADDR` | no | `0.0.0.0:8080` | HTTP listen address. |
| `MOCK_SAML_SUBJECT` | no | `member-user-1` | The assertion `NameID` (persistent format). |
| `MOCK_SAML_EMAIL` | no | `member.user@example.test` | The `email` attribute value. |
| `MOCK_SAML_GROUPS` | no | `member` | Comma-separated `groups` attribute values. |

## Telemetry

The binary does not register OTEL providers or `eshu_dp_*` metrics; it logs
through the standard library `log/slog` package to stderr. This matches the
`admin-status` CLI's precedent (`go/cmd/admin-status`): a synthetic test
fixture with no database and no production telemetry contract does not need
the runtime OTEL bootstrap. (crewjam's request handling logs through its own
`logger.Interface`, wired to stderr in `NewServer`, because its error paths
call `Printf` unconditionally.)

## Gotchas / invariants

- single identity, no login form: every AuthnRequest is answered as the
  configured identity with no credential prompt
- the RSA signing key is ephemeral per boot (`newEphemeralKeyPair` in
  `keys.go`), a deliberate divergence from `mock-oidc-idp`'s committed static
  key: no key material can be scraped from the image or replayed across
  restarts. Restarting the container invalidates previously sealed
  `metadata_xml` snapshots — re-fetch `/metadata` and reseal the provider
  config after every restart
- signatures use RSA-SHA256 (`dsig.RSASHA256SignatureMethod`): crewjam
  defaults to RSA-SHA1, which this mock must never emit
- `ValidDuration` is one year, not crewjam's 48-hour default, so sealed
  snapshots survive long-lived E2E stacks
- the `groups` and `email` custom attributes carry an empty `FriendlyName` on
  purpose: the production verifier indexes `Name` and `FriendlyName`
  separately (`saml_verifier.go`), so equal values would double-count
- SP-initiated flow only: there is no IdP-initiated endpoint, no SLO, no
  assertion encryption (the synthesized SP metadata carries no key
  descriptors), and no SP registry — the provider trusts the Issuer and ACS
  URL the request itself carries
- the ACS must complete within crewjam's 90-second `MaxIssueDelay`
  (SP-enforced on the `IssueInstant`): an E2E leg slower than that fails
  closed. This window is crewjam's, not this mock's to widen — document slow
  legs instead

## Performance & observability evidence

This binary is a **test-only** mock SAML IdP: it is built solely for the
#11889 auth E2E stack and is deliberately kept out of the released
production image. It carries no product-runtime performance or
observability contract.

## Related docs

- `go/internal/samlauth/README.md` — the production SAML provider-config
  service this binary's output is validated against
- `go/internal/query/saml_handler.go` — the production login/ACS handler
  whose `CrewjamSAMLVerifier` this binary's responses must satisfy
- `go/cmd/mock-oidc-idp/README.md` — the sibling mock OIDC IdP this binary
  mirrors
