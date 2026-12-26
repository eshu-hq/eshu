# Releasing Core Eshu and SDK Modules

SDK Go modules (`apicontract`, `collector`, `factschema`, `runtimecontract`,
`wirecontract`) are released exclusively from
[`eshu-hq/eshu-sdk`](https://github.com/eshu-hq/eshu-sdk). The legacy in-tree
`sdk/go/*` copies were retired in
[#13348](https://github.com/eshu-hq/eshu/issues/13348); do not tag `sdk/go/*`
from this repository. See [SDK Compatibility](docs/public/extend/index.md) for
the supported module versions.

The core Eshu release (a bare `vX.Y.Z` tag that publishes the Docker image and
CLI binaries) is cut from this repository. The deployment Helm chart is released
from [eshu-deploy](https://github.com/eshu-hq/eshu-deploy).

## Core releases and the `release-publish` approval gate

Pushing a bare `vX.Y.Z` tag starts two release workflows: `build.yml` compiles the
binaries and stages a *draft* release, while `Publish Image`
(`docker-publish.yml`) builds and pushes the images, then attaches the image
SBOM and publishes the release.

No image or release publishes without a person approving it on GitHub
([#12181](https://github.com/eshu-hq/eshu/issues/12181)). On a tag push,
and on a manual `workflow_dispatch` run that targets any tag (including a
bare-semver tag like `1.2.3`) with `mode=release`, the `release-approval`
job in `docker-publish.yml` requests the `release-publish` GitHub
Environment, whose required reviewer must approve before any publish job
(image, mock, and console pushes, moving-tag promotion, SBOM attach and
release publication) may run. A rejected approval fails the publish jobs
closed and the draft release stays a draft.

To approve, open the `Publish Image` run for the tag, review the pending
deployment, and approve it. The approval wait consumes no CI minutes; GitHub
cancels the run when nobody approves within 30 days. Non-tag branch
`workflow_dispatch` runs and pull-request dry-run builds never request this
approval and are not blocked by it.

## Updating SDK pins in `eshu`

1. Cut and verify the new module tag in `eshu-hq/eshu-sdk`.
2. Bump the pinned version in `go/go.mod` (and run `go mod tidy`). Update
   `examples/collector-extensions/scorecard`,
   `examples/collector-extensions/pagerduty`, and `templates/collector` when
   their pins move.
3. Let `.github/workflows/factschema-diff.yml` compare the baseline and updated
   `github.com/eshu-hq/eshu-sdk/factschema` pins, and let
   `.github/workflows/payload-usage-manifest.yml` verify typed consumer usage
   against the updated schemas.
4. Update the compatibility table in `docs/public/extend/index.md` in the same
   pull request.
