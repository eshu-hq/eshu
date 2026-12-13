# Release Log

This log records Eshu releases that change the CLI, MCP/API behavior, graph
runtime, deployment defaults, or published artifacts.

## Releases

- Current prerelease train: [`v0.0.3-pre-release-*`](../roadmap.md). Stable
  `v0.0.3` has not been cut yet; the public roadmap lists the gates that still
  need runtime, collector, API/MCP, deployment, and performance proof.
- [v0.0.2](v0.0.2.md) - Dead-code finding matures for Go and Node/TypeScript,
  local runtime behavior gets faster again, and release artifacts move to the
  `v0.0.2` tag.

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

A draft that stays unpublished means one of the two workflows failed. Rerun the
failed job: both jobs are safe to rerun, including after publication. If more
than one draft exists for the tag, delete the extra drafts first. A release that
is already published without all six assets cannot be repaired, so cut a new
tag. `v0.0.3-pre-release-20` is such a release and has no assets.

## Artifact Verification

Release container images published by `.github/workflows/docker-publish.yml`
are keylessly signed with Sigstore cosign. The workflow also publishes build
provenance and SPDX SBOM attestations for the pushed image digest, and tag
releases attach the generated image SBOM to the GitHub Release.

For a tag release, replace `<tag>` with the exact release tag:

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

For non-tag images published from `main`, use
`refs/heads/main` in `WORKFLOW_IDENTITY`.

## Image Tags

`.github/workflows/docker-publish.yml` publishes images on tagged releases
(`v*`, always dual-arch `linux/amd64,linux/arm64`) and on manual
`workflow_dispatch` (defaulting to `linux/amd64`, with an optional
`linux/amd64,linux/arm64` choice). Routine merges to `main` do not trigger
automatic image builds. Every publish run writes an immutable per-commit tag:

- `sha-<full commit sha>` — written by every publish run. It exists if and
  only if that commit's run pushed an image, so it is the handle the
  post-publish Trivy scan and the promotion guard both address.
- `main` and `latest` — moving tags, promoted AFTER a `main` dispatch by the
  `promote-moving-tags` job behind a commit-ancestry guard (preserving the
  exact signed digest with `--prefer-index=false`): an older, still-running
  publish never moves them backward past a newer commit.
- `pr-<number>` — pull-request builds only; never pushed to the registry.
- `<version>`, `<major>.<minor>`, `<major>` — tag releases (`v*`) only.

A manual `workflow_dispatch` on another branch pushes that branch's tag
instead; dispatches on `main` promote the moving tags. Tag pushes promote
nothing: their semver tags are immutable.
