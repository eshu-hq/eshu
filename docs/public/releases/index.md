# Release Log

This log records Eshu releases that change the CLI, MCP/API behavior, graph
runtime, deployment defaults, or published artifacts.

## Releases

- **Current prerelease train**: [`v0.0.3-pre-release-*`](../roadmap.md) (and
  initial `v0.1.0` core launch tag; see [Extend & SDK Compatibility](../extend/index.md#published-launch-releases-core-v010)).
  The public roadmap tracks gates requiring runtime, collector, API/MCP,
  deployment, and performance proof.
- **[v0.0.2](#v002-may-8-2026)**: Matured Go and Node/TypeScript dead-code
  roots, restored fast local runtime defaults, added MCP call guardrails, and
  updated Helm/Argo CD deployment defaults.

## Release Publication

The repository has GitHub Immutable Releases enabled, so a published release
accepts no more assets. A `v*` tag release is staged as a draft and published
last:

1. `.github/workflows/build.yml` (`Create Release`) creates the draft and
   uploads the four CLI binaries and `SHA256SUMS`.
2. `.github/workflows/docker-publish.yml`
   (`Publish Release (attach image SBOM)`) waits up to 30 minutes for that
   draft, attaches `eshu-image-sbom.spdx.json`, requires exactly those six
   assets, checks the binaries with `sha256sum -c`, and publishes. No other job
   publishes a release.

A draft that stays unpublished means one of the two workflows failed; rerun the
failed job (both are idempotent). Delete extra drafts if more than one exists
for a tag. A release already published without all six assets cannot be
repaired — cut a new tag (`v0.0.3-pre-release-20` is such a release and has no
assets).

## Artifact Verification

Release container images published by `.github/workflows/docker-publish.yml`
are keylessly signed with Sigstore cosign, with build provenance and SPDX SBOM
attestations on the pushed digest and `eshu-image-sbom.spdx.json` attached to
tag releases.

For a tag release (use `refs/heads/main` in `WORKFLOW_IDENTITY` for non-tag
`main` images):

```bash
TAG=<tag>
IMAGE="ghcr.io/eshu-hq/eshu:${TAG}"
REPO=eshu-hq/eshu
WORKFLOW_IDENTITY="https://github.com/eshu-hq/eshu/.github/workflows/docker-publish.yml@refs/tags/${TAG}"

cosign verify "${IMAGE}" \
  --certificate-identity "${WORKFLOW_IDENTITY}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"

gh attestation verify "oci://${IMAGE}" -R "${REPO}"

gh attestation verify "oci://${IMAGE}" \
  -R "${REPO}" \
  --predicate-type https://spdx.dev/Document/v2.3

gh release download "${TAG}" \
  --repo "${REPO}" \
  --pattern 'eshu-image-sbom.spdx.json'
```

## Image Tags

`.github/workflows/docker-publish.yml` publishes on tagged releases (`v*`,
dual-arch `linux/amd64,linux/arm64`) and manual `workflow_dispatch` (default
`linux/amd64`, optional dual-arch). Routine merges to `main` do not trigger
automatic builds. Every publish writes an immutable `sha-<full commit sha>` tag
(addressed by post-publish Trivy scans and the promotion guard):

- `main` and `latest`: moving tags promoted after a `main` dispatch by
  `promote-moving-tags` behind a commit-ancestry guard (`--prefer-index=false`)
  so an older publish never rewinds them.
- `pr-<number>`: pull-request builds only; never pushed.
- `<version>`, `<major>.<minor>`, `<major>`: immutable tag releases (`v*`)
  only.

## v0.0.2 (May 8, 2026)

Source commit: `3a642b7c5da1eae9049c1f5b6369f03593ffaa7b`

### Highlights

- **Go dead-code roots**: Treats function values, dependency-injection
  callbacks, interface returns, method sets, and type references as reachability
  roots. Added a dead-code fixture inventory across parser-supported languages.
- **Node / JS / TS / TSX dead-code roots**: Treats package entrypoints, `bin`
  targets, package exports, Next.js routes, Express registrations, configured
  Hapi/lib-api-hapi handler exports, TypeScript interface implementation
  methods, and bounded static module references as root evidence (still
  conservative `derived` truth, not cleanup-safe `exact` truth).
- **Local runtime selection**: Setting a NornicDB binary path alone no longer
  forces process mode; process mode requires explicit runtime opt-in (see
  [Graph Backend Operations](../reference/graph-backend-operations.md)).
  Post-fix self-repo projection completed in ~19.4s (discovery ~7.85s; Go
  grouped writes 0.003–0.004s average).
- **MCP/API call guardrails**: Added repo instructions requiring scoped calls,
  limits, timeouts, truncation checks, cheap preflights, and summary-before-
  payload reads.
- **Deployment defaults**: Updated Helm chart (`0.0.2`, `appVersion: v0.0.2`),
  Argo CD, and minimal manifests to `v0.0.2`.

### Artifacts And Merged PRs

- Release: <https://github.com/eshu-hq/eshu/releases/tag/v0.0.2>
- Image: `ghcr.io/eshu-hq/eshu:v0.0.2`
- Helm chart: `oci://ghcr.io/eshu-hq/charts/eshu` (`0.0.2`)
- CLI binaries: `eshu-linux-x86_64`, `eshu-macos-arm64`
- PRs:
  [#5](https://github.com/eshu-hq/eshu/pull/5) (Go dead-code roots),
  [#6](https://github.com/eshu-hq/eshu/pull/6) (MCP guardrails),
  [#7](https://github.com/eshu-hq/eshu/pull/7) (v0.0.2 release prep),
  [#10](https://github.com/eshu-hq/eshu/pull/10) (Node/TS dead-code roots).

Verification covered Go package test suites (`cmd/eshu`, `cmd/api`,
`cmd/mcp-server`, `cmd/ingester`, `internal/parser`, `internal/query`,
`internal/reducer`, `internal/collector`, `internal/storage/cypher`),
`helm lint deploy/helm/eshu`, `scripts/check-docs-stale.sh --all`,
`scripts/verify-doc-claims.sh`, strict `mkdocs build`, and `git diff --check`.
