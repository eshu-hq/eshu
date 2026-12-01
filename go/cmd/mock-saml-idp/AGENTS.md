# AGENTS.md — cmd/mock-saml-idp guidance for LLM assistants

## Read first

1. `go/cmd/mock-saml-idp/README.md` — purpose, configuration, invariants
2. `go/cmd/mock-saml-idp/server.go` — `Server`, the fixed session provider,
   the synthesized SP provider
3. `go/internal/query/saml_verifier.go` — `CrewjamSAMLRequestBuilder`,
   `CrewjamSAMLVerifier`, the production SP this mock IdP must stay
   compatible with
4. `go/internal/samlauth/metadata.go` — `ValidateIdentityProviderMetadata`,
   the production metadata contract this mock's `/metadata` must satisfy

## Invariants this package enforces

- **Single configured identity, no login UI** — `fixedSessionProvider`
  answers every AuthnRequest as the configured identity. Any change that
  adds a credential form or an SP registry violates the "mock, not a real
  IdP" contract this binary exists for.
- **Ephemeral signing key** — `newEphemeralKeyPair` in `keys.go` mints a
  fresh RSA-2048 key and self-signed certificate per boot. Do not commit a
  static key, persist the key, or log it: a restart must invalidate
  previously sealed `metadata_xml` snapshots (re-fetch `/metadata` and
  reseal). It must never be reused outside this binary.
- **RSA-SHA256 signatures** — `NewServer` sets
  `dsig.RSASHA256SignatureMethod` explicitly. crewjam defaults to RSA-SHA1;
  dropping the override reintroduces a weak signature algorithm into a
  published image.
- **Independent entity ID** — `MetadataURL` is parsed from
  `MOCK_SAML_ENTITY_ID`, never derived from the base URL. Do not couple
  them: the entity ID is the sealed provider config's expected issuer, while
  the base URL is the reachable address, and the E2E stack needs them to
  differ.
- **Empty FriendlyName on custom attributes** — the `groups` and `email`
  attributes set `FriendlyName: ""` because the production verifier indexes
  `Name` and `FriendlyName` separately; equal values double-count. The
  SP-acceptance test pins single values under both keys.
- **No SP registry, no IdP-initiated flow, no SLO, no encryption** —
  `synthesizedSPProvider` trusts the Issuer/ACS the request carries and
  returns one HTTP-POST ACS endpoint with no key descriptors. `Mux` mounts
  only `/metadata` and `/sso`; do not route through `idp.Handler()`, which
  would mount metadata at the entity-ID path.
- **Non-nil crewjam logger** — crewjam's error paths call `Logger.Printf`
  unconditionally; a nil logger panics on the first malformed request.
- **No OTEL bootstrap** — matches `go/cmd/admin-status`'s precedent: a
  synthetic test fixture with no database does not need the runtime
  telemetry framework. Do not add `internal/telemetry` wiring here.

## Common changes and how to scope them

- **Add a second synthetic identity/persona** → today `ServerConfig.Identity`
  is one value read once at startup (`configFromEnv` in `main.go`). Run a
  second `MOCK_SAML_*`-configured container (matching how the existing
  Compose pattern runs one identity per container) rather than extending
  `/sso` with request-time selection — the latter changes the "no login UI,
  one process one identity" invariant above.
- **Support signed AuthnRequests** → crewjam's `Validate` currently rejects
  requests when the IdP metadata sets `WantAuthnRequestsSigned`; this mock's
  metadata never sets it. Only add SP-signature verification if a real SP
  under test starts signing, and check `service_provider.go`'s redirect
  verification path first.
- **Support assertion encryption** → the synthesized SP metadata carries no
  key descriptors, so crewjam sends plain assertions. Adding encryption
  means minting and sealing an SP keypair per test stack — confirm the E2E
  stack needs it before paying that cost.

## Failure modes and how to debug

- Symptom: `MOCK_SAML_ENTITY_ID is required` (or `MOCK_SAML_BASE_URL`) at
  startup → cause: the env var is unset → set it to the exact entity/URL the
  sealed provider config and the compose network expect.
- Symptom: Eshu rejects the response with an issuer mismatch → cause: the
  sealed `metadata_xml` predates a container restart (the key rotated) →
  re-fetch `/metadata` and reseal the provider config.
- Symptom: `cannot handle request from unknown service provider` → cause:
  the AuthnRequest carries no Issuer or no ACS URL → the requesting SP is
  misconfigured; this mock never holds a registry, so the fix is on the SP
  side.
- Symptom: ACS 401 with `assertion_expired` → cause: the login leg took
  longer than crewjam's 90-second `MaxIssueDelay` → shorten the leg; the
  window is not this mock's to widen.
