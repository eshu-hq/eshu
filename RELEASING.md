# Releasing The SDK Modules

> **Canonical SDK repository:** New SDK releases are cut from
> [`eshu-hq/eshu-sdk`](https://github.com/eshu-hq/eshu-sdk)
> (`apicontract/v0.1.0`, `collector/v0.2.0`, `factschema/v0.1.0`,
> `runtimecontract/v0.1.0`, `wirecontract/v0.1.0`). The `sdk/go/*` module
> tagging flow below inside `eshu` is **legacy-only** (for historical pins and
> in-tree gate inputs); see
> [SDK Compatibility](docs/public/extend/sdk-compatibility.md).

This page explains how to tag the three legacy public Go modules that live
inside this repository:

| Module | Who pins it |
| --- | --- |
| `sdk/go/collector` | Authors of external collectors. |
| `sdk/go/factschema` | Authors of external collectors, alongside `collector`. |
| `sdk/go/apicontract` | Thin API clients, such as the command families in `eshu-cli`. |

The core Eshu release (a bare `vX.Y.Z` tag that publishes the Docker image and
CLI binaries) is a separate process with its own checklist. The deployment Helm
chart is released from [eshu-deploy](https://github.com/eshu-hq/eshu-deploy).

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

Each SDK module is a Go
[subdirectory module](https://go.dev/ref/mod#vcs-branch): it has its own
`go.mod` inside this repository and its own tag of the form
`<module-dir>/vX.Y.Z`. That is how the Go module proxy resolves
`go get github.com/eshu-hq/eshu/sdk/go/collector@vX.Y.Z` to the right
directory at the right commit without a whole-repository release.

## Who tags a release

Only a maintainer pushes SDK tags. Once a tag is pushed, the Go module proxy
(`proxy.golang.org`) caches that version permanently, so a mistake cannot be
taken back.

A contributor preparing a release opens a pull request with the changelog,
docs, and CI changes, and lists the exact tag commands and versions in its
description. A maintainer runs those commands after the pull request merges.

## Check before you tag

1. The pull request with the release-worthy change (changelog entry, schema
   change, new decode function) is merged to `main`.
2. The compatibility gate for the module is green on `main`:
   - `sdk/go/factschema`: `.github/workflows/factschema-diff.yml` catches a
     breaking change that was not given a major version bump. To re-run it
     locally against the last release, use
     `bash scripts/verify-factschema-diff.sh -base-ref sdk/go/factschema/v<last>`.
   - `sdk/go/apicontract`: run `go test ./... -count=1` inside
     `sdk/go/apicontract`, then `go test -count=1` in each core package that
     feeds it (`go/internal/query/querycontract`,
     `go/internal/mcp/contract/tool`, `go/internal/envregistry`). The
     committed `testdata/golden/*.json` files must match the live core types
     on both sides, and the module must not import `go/internal`.
3. The module's `CHANGELOG.md` (`sdk/go/collector/`, `sdk/go/factschema/`, or
   `sdk/go/apicontract/`) has its `[Unreleased]` section renamed to the new
   version and today's date.
4. `docs/public/extend/sdk-compatibility.md` has a row for the new version
   (SDK module version, core release, wire protocol, fixture-pack version),
   added before or in the same pull request as the tag. The `apicontract` row
   goes in that page's API wire-contract section, because it has no fixture
   pack or collector wire protocol.

## Tag the release

Start from a clean, up-to-date `main` checkout, not a stale worktree:

```bash
git fetch origin
git checkout main
git pull --ff-only

# Confirm the exact commit being tagged.
git rev-parse HEAD
```

Tag each module on its own. When you release several together, tag them at the
same commit:

```bash
git tag sdk/go/collector/vX.Y.Z <sha>
git tag sdk/go/factschema/vX.Y.Z <sha>
git tag sdk/go/apicontract/vX.Y.Z <sha>
```

Push each tag. Every push is a separate action that cannot be undone:

```bash
git push origin sdk/go/collector/vX.Y.Z
git push origin sdk/go/factschema/vX.Y.Z
git push origin sdk/go/apicontract/vX.Y.Z
```

## Confirm the tag resolves

From a scratch module outside the repository, fetch each new version through
the public Go module proxy:

```bash
mkdir -p /tmp/eshu-sdk-proxy-check && cd /tmp/eshu-sdk-proxy-check
go mod init proxycheck
go get github.com/eshu-hq/eshu/sdk/go/collector@vX.Y.Z
go get github.com/eshu-hq/eshu/sdk/go/factschema@vX.Y.Z
go get github.com/eshu-hq/eshu/sdk/go/apicontract@vX.Y.Z
```

A successful `go get` prints the resolved version and updates `go.mod` and
`go.sum`. A failure means the tag path, the module line in `go.mod`, or the
proxy cache disagree. Fix that before you announce the release.

## How the first versions were chosen

| Module | First version | Why |
| --- | --- | --- |
| `sdk/go/collector` | `v0.1.0` | The collector SDK docs had promised a `v0.1.x` line since the SDK was created, so the first tag starts that line. |
| `sdk/go/factschema` | `v0.1.0` | A new module with no earlier tag. Starting at `v0.1.0` keeps it in step with `collector`, though the two version independently afterward. |
| `sdk/go/apicontract` | `v0.1.0` | The first tag of the API wire-contract module, using the same convention as its siblings. |

All three are `v0` releases. Under Go module rules, `v0` promises no backward
compatibility between minor versions, which matches where these modules are
today: code inside this repository is still their main user. Move a module to
`v1.0.0` only after an external consumer outside this repository has pinned it
and upgraded across at least one release.

## After tagging

1. Run the `go get` check above and paste its output into the release
   announcement or tracking issue.
2. If the new version changes what an external consumer should `require`,
   update the comment in `examples/collector-extensions/scorecard/go.mod` (see
   "Pinning story" in `examples/collector-extensions/scorecard/README.md`).
3. Add the row to `docs/public/extend/sdk-compatibility.md` if it was not added
   before the tag.
