# Supply-chain Collector Environment

This page covers security-alert and CI/CD run collector configuration, plus the
SBOM attestation target contract below.

## SBOM Attestation Collector

SBOM and attestation collection runs from the extracted satellite
(`eshu-hq/eshu-collector-sbom-attestation`). Collector configuration defines
explicit `targets` with `source_type=configured_source` for HTTP(S) document
URLs or `source_type=oci_referrer` for registry referrer documents. Supported
document formats are CycloneDX, SPDX, and in-toto statements.

`oci_referrer` targets set `provider`, `registry`, `repository`,
`subject_digest`, and `referrer_digest`. Static-credential providers read
secrets from the `username_env`, `password_env`, and `bearer_token_env`
variables. A `provider=ecr` target needs no static credentials: the satellite
mints short-lived OCI Distribution basic-auth from the AWS
`GetAuthorizationToken` exchange using the AWS default credential chain, the
same auth path the OCI registry collector uses. Optional target fields `region`
and `aws_profile` select the AWS config, and `registry_host` overrides the
registry host when it differs from `registry`. Decoded ECR tokens are used only
as request credentials and are never logged.

Satellites emit typed source facts only. Reducer-owned
`reducer_sbom_attestation_attachment` facts decide whether a document subject
is attached, mismatched, unverified, parse-only, unknown, ambiguous, or
unparseable. Signature verification status remains separate from subject
attachment status.

The `collector-sbom-attestation` binary that read `ESHU_SBOM_ATTESTATION_*`
claim-loop variables is deleted (eshu-hq/eshu#10450); satellite claims are
driven through `ESHU_COLLECTOR_INSTANCES_JSON` like every other collector, so
the prefixed variables are gone with the binary.

## Security Alert Collector

Security-alert collection runs from the extracted satellite
(`eshu-hq/eshu-collector-security-alerts`, #10620). The in-tree
`eshu-collector-security-alerts` binary that read the
`ESHU_SECURITY_ALERT_*` variables is deleted, so the prefixed variables are
gone with the binary; satellite claims are driven through
`ESHU_COLLECTOR_INSTANCES_JSON` like every other collector. The target
contract below is the satellite activation contract.

The security-alert collector is claim-only: it selects an enabled `security_alert` instance from
`ESHU_COLLECTOR_INSTANCES_JSON` and emits only `security_alert.repository_alert` facts. Each target polls
GitHub Dependabot alerts in one scope (`scope`, default `repository`) with one credential shape (`auth_mode`, default `token_env`):

- `scope: "repository"` polls `GET /repos/{owner}/{repo}/dependabot/alerts` and must include
  `repository` and `allowed_repositories`.
- `scope: "org"` polls `GET /orgs/{org}/dependabot/alerts` and must include `organization` and
  `allowed_repositories`, never `repository`. A truncated org read falls back to bounded per-repository reads; see
  [the org-scope window](security-intelligence-provider-alert-parity.md#org-scope-window-and-per-repository-fan-out).
- `auth_mode: "token_env"` sends a static bearer token resolved once at process startup from `token_env`.
- `auth_mode: "github_app"` mints an installation token per claim (never persisted, logged, or emitted)
  from `github_app_id_env`, `github_app_installation_id_env`, and `github_app_private_key_env`
  (the existing `GITHUB_APP_*` secret envs). The modes never mix on one target. See the
  `eshu-collector-security-alerts` satellite for the mint behavior.

Optional `api_base_url` overrides must use HTTPS because the runtime sends the bearer token to that endpoint.

Credentials must come from private env vars named by `token_env` or the `github_app_*_env`
references; never commit token values, App private keys, repository names, alert URLs, or payloads.
The satellite's provider-access preflight is the one-shot access check before fanout,
using the same instance JSON, credential resolution, allowlist, and client: one bounded request per target
(minting first for `github_app`), sanitized failures only. Run it against a real installation before relying
on a new App credential.

## CI/CD Run Collector

CI/CD run collection runs from its extracted satellite
(`eshu-hq/eshu-collector-cicd-run`) hosted through
`eshu-collector-component-extension` (#13257); the in-tree
`collector-cicd-run` binary was removed. Each configured `ci_cd_run` target
requires `provider`, `scope_id`, `repository` (or GitHub `organization`), and
optional `allowed_repositories`. GitHub Actions targets accept one of three
exclusive credential shapes: `auth_mode: "token_env"` (the default) resolves
`token_env` from the satellite environment; `auth_mode: "host_minted"` uses a
per-claim installation token injected by the component-extension host on the
request config; `auth_mode: "github_app"` resolves `github_app_id_env`,
`github_app_installation_id_env`, and `github_app_private_key_env` from private
environment variables and mints one installation token per claim. The App
installation needs Actions read permission on the target repository. GitLab CI
retains its `token_env` requirement and ignores GitHub-only fields. GitHub
`max_jobs` and `max_artifacts` must each be 1–500; `max_runs` is 0–100 with
zero taking the runtime default (10). Optional `api_base_url` overrides require
HTTPS because the runtime sends the bearer token to that endpoint.

The webhook intake host verifies GitHub HMAC signatures for `workflow_run` and
`workflow_job`, then stores their bounded identities in the durable Actions
inbox. An exact duplicate delivery returns HTTP 202 without changing its
inbox row; a signed retry that reuses a delivery ID for a different run or job
returns HTTP 409 and leaves the original row intact. The coordinator admits
collection only for matching configured GitHub repository scopes. Enable the
listener and App credential wiring in the deployment configuration; scheduled
bounded collection remains the backfill path for missed events. An inbox entry
only triggers collection: the satellite fetches authoritative run, job,
artifact, and deployment metadata and emits only `ci.*` source facts. Reducers
own graph and correlation truth.

Every claim cycle collects the target's most recent runs, one fully
populated fact-set per run, up to `max_runs` (an omitted or zero `max_runs`
defaults to 10; the hard cap is 100). Each run's facts are keyed by provider
run ID, so re-collecting the same window on a later cycle is an idempotent
upsert at projection. When the fetched runs page is truncated — meaning GitHub
may have additional runs beyond the window `max_runs` bounds — the satellite
emits a `ci.warning` fact with `reason: "runs_truncated"` and marks the
generation partial. Widening `max_runs` (up to the 100 cap) shrinks the window
between collection cycles that a single `runs_truncated` warning can span.

Worker-side claim polling, lease TTL, heartbeat, and host-minted GitHub App
configuration are owned by `collector-component-extension` (see the
[Environment Variable Reference](env-registry/collectors-platform.md#collector-component-extension)).
Static tokens and App private keys must come from private environment variables
named by the target references; never put resolved values, private repository
names, run URLs, artifact names, or copied payloads in public files or metric
labels.
