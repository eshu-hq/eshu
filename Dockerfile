# Multi-stage build for Eshu (Go-only)

ARG ESHU_XX_IMAGE=tonistiigi/xx:1.5.0@sha256:0c6a569797744e45955f39d4f7538ac344bfb7ebf0a54006a0a4297b153ccf0f
ARG ESHU_GO_IMAGE=golang:1.26.12-alpine@sha256:e48d0fb2a2d1aa6959b08cc4424ac6ec0f166af3812b6beec13b56dfc401c674
ARG ESHU_ALPINE_IMAGE=alpine:3.21@sha256:48b0309ca019d89d40f670aa1bc06e426dc0931948452e8491e3d65087abc07d

# xx provides cross-compilation helpers (clang + target sysroot selection).
# Using --platform=$BUILDPLATFORM throughout avoids running Go 1.26 under
# QEMU amd64 emulation, which causes runtime crashes on arm64 hosts.
FROM --platform=$BUILDPLATFORM ${ESHU_XX_IMAGE} AS xx

FROM --platform=$BUILDPLATFORM ${ESHU_GO_IMAGE} AS builder
COPY --from=xx /usr/bin/xx-* /usr/bin/

ARG TARGETPLATFORM
ARG ESHU_VERSION=dev
# SOURCE_DATE_EPOCH feeds the cgo toolchain (clang/lld) for reproducible
# builds. It is a plain
# ARG, never an unconditional ENV: BuildKit injects a *provided* ARG into this
# stage's RUN environment automatically, while `ENV SOURCE_DATE_EPOCH=${...}`
# materializes an EMPTY string when the arg is not passed (any local
# `docker compose up --build`), and clang hard-errors on an empty
# SOURCE_DATE_EPOCH. Unset must stay unset.
ARG SOURCE_DATE_EPOCH

# git for module fetches; all 12 core binaries and mock targets compile pure-Go
# with CGO_ENABLED=0 (tree-sitter/CGO parsing lives in collector-git-satellite).
RUN apk add --no-cache git

WORKDIR /build

# Download modules natively (avoids QEMU + Go 1.26 TLS/crypto panics).
COPY go/go.mod go/go.sum ./go/
RUN cd go && GONOSUMDB='*' GONOSUMCHECK='*' go mod download

# Copy Go source.
COPY go/ ./go/

# Build all 12 Go binaries pure-Go (CGO_ENABLED=0). xx-go sets GOOS and GOARCH
# for the target platform; tree-sitter/CGO parsing lives in the out-of-tree
# eshu-collector-git satellite (collector-git-satellite stage below).
# The eshu-api satellite repo owns the HTTP API server (api-satellite stage
# below); go/cmd/core-api builds the headless eshu-core-api binary.
RUN cd go \
    && export CGO_ENABLED=0 \
    && export GOFLAGS="-buildvcs=false" \
    && LDFLAGS="-s -w -buildid= -X github.com/eshu-hq/eshu/go/internal/buildinfo.Version=${ESHU_VERSION}" \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu ./cmd/eshu \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-ingester ./cmd/ingester \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-bootstrap-index ./cmd/bootstrap-index \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-reducer ./cmd/reducer \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-projector ./cmd/projector \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-collector-git ./cmd/collector-git \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-collector-component-extension ./cmd/collector-component-extension \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-webhook-intake ./cmd/webhook-intake \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-derived-planner ./cmd/derived-planner \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-bootstrap-data-plane ./cmd/bootstrap-data-plane \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-admin-status ./cmd/admin-status \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /go-bin/eshu-core-api ./cmd/core-api

# mcp-satellite: the extracted MCP server (#9670). The in-tree go/cmd/mcp-server
# is gone, but the E2E fresh stack (compose/docker-compose.e2e.yaml under
# $ESHU_DEPLOY_CHECKOUT) still builds this image with ESHU_REPO_ROOT at this
# checkout and starts the binary at its old path with satellite flags
# (-addr/-core-base-url).
# COPY the digest-pinned satellite release binary under its old path so the
# stack keeps serving the same contract. 0.3.0 is digest
# sha256:02f166a064a50a009cf10fb3ea17c4a9b475b24466f26370b246ba6862c1b290
# (ghcr.io/eshu-hq/eshu-mcp tags 0.3.0/0.3/0; 228-tool registry — 224 under
# ESHU_MCP_QUERY_PROFILE=production — serving Streamable HTTP POST/DELETE /mcp
# alongside legacy HTTP+SSE GET /sse + POST /mcp/message, GET /health +
# GET /healthz, and the 3-tool router find_tool/call_tool/batch_call_tools).
# Like the mocks below, this stage MUST stay before "Production stage".
FROM ghcr.io/eshu-hq/eshu-mcp:0.3.0@sha256:02f166a064a50a009cf10fb3ea17c4a9b475b24466f26370b246ba6862c1b290 AS mcp-satellite

# api-satellite: the extracted standalone HTTP API server (#11453, #13260).
# The in-tree api tree is gone from the builder above (#11456 removed
# go/cmd/api); the E2E fresh stack and the release image keep serving the HTTP
# API contract from this digest-pinned satellite release binary at the old
# installed path. Satellite build 43c84204 (commit
# 43c8420496463f3c0f896f86cb04b671a64eedf9) serves standalone directly against
# Postgres and Neo4j: it takes -addr (default :8080) and no --core-base-url
# flag (eshu-hq/eshu-api cmd/eshu-api/main.go). It serves GET /health and
# GET /readyz; it has no /healthz.
FROM ghcr.io/eshu-hq/eshu-api:sha-43c8420496463f3c0f896f86cb04b671a64eedf9@sha256:db6bb1615127e28efef6700fc4345542bd54b59aea676734c415c196f21d409b AS api-satellite

# collector-git-satellite: the extracted Git repository parser/collector
# satellite (#13355, Wave 3A). Core binaries (eshu-ingester,
# eshu-bootstrap-index, eshu-collector-git) stay 100% pure-Go (CGO_ENABLED=0)
# and invoke this digest-pinned satellite binary over collector-sdk/v1alpha4
# NDJSON streaming at /usr/local/bin/eshu-collector-git-satellite (overridable
# via ESHU_COLLECTOR_GIT_SATELLITE_BINARY). Like mcp-satellite and
# api-satellite, this stage MUST stay before "Production stage".
FROM ghcr.io/eshu-hq/eshu-collector-git:sha-c29c75cb8907c429dfe982b77bef4626d3337edd@sha256:0f7815d960c8c1eba1e0428bfa10cd613a08c63ead337ceb37744c5953549f08 AS collector-git-satellite

# mock-oidc-idp: E2E-only synthetic OIDC IdP (issue #4971), built and shipped
# as its own image, never as part of the product image below. A no-auth,
# any-caller token-minting IdP must not ship inside the released Eshu image
# (Trivy/auditors correctly flag auth-bypass tooling in a security product's
# image, and a compromised orchestrator could start it inside the trust
# boundary via an explicit `command:` override). It is built in its own stage
# off `builder`, so /go-bin/ — and therefore the production stage's
# `COPY --from=builder /go-bin/` below — never contains it. This stage and
# the mock-github and mock-saml-idp stages below it MUST stay before
# "Production stage": plain `docker build .` / `docker compose build`
# without a target resolves to whichever stage is LAST in this file: the
# production stage must remain that last stage, with mock-oidc-idp,
# mock-github, and mock-saml-idp reached only via an explicit `--target`
# (see compose/docker-compose.e2e.yaml under $ESHU_DEPLOY_CHECKOUT; the
# stack moved to eshu-deploy under #8871).
FROM builder AS mock-oidc-builder
# Redeclare so a provided epoch reaches this stage's RUN too — ARGs do not
# cross stage boundaries, and the builder stage no longer leaks it via ENV.
ARG SOURCE_DATE_EPOCH
RUN cd go \
    && export CGO_ENABLED=0 \
    && export GOFLAGS="-buildvcs=false" \
    && LDFLAGS="-s -w -buildid= -X github.com/eshu-hq/eshu/go/internal/buildinfo.Version=${ESHU_VERSION}" \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /mock-bin/eshu-mock-oidc-idp ./cmd/mock-oidc-idp

FROM ${ESHU_ALPINE_IMAGE} AS mock-oidc-idp

# The mock images are published (docker-publish.yml), so they carry the
# runtime stage's Alpine security floors for the packages this stage
# installs or inherits from the base (#12080; see the runtime comment for
# the CVEs). libexpat is omitted: it reaches the runtime stage through
# git, which the mocks do not install. Keep these floors in lockstep with
# the runtime stage; the Trivy image scan covers the published mocks.
RUN apk add --no-cache curl "c-ares>=1.34.9-r0" \
    "libssl3>=3.3.7-r2" "libcrypto3>=3.3.7-r2" \
    "musl>=1.2.5-r12" "musl-utils>=1.2.5-r12" "zlib>=1.4-r0" \
    "busybox>=1.37.0-r15" "busybox-binsh>=1.37.0-r15" "ssl_client>=1.37.0-r15"

COPY --from=mock-oidc-builder /mock-bin/ /usr/local/bin/

RUN adduser -D -u 10001 mock-oidc-idp

EXPOSE 8080

USER mock-oidc-idp

HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD curl -fsS http://localhost:8080/.well-known/openid-configuration || exit 1

CMD ["eshu-mock-oidc-idp"]

# mock-github: E2E-only synthetic GitHub OAuth2/REST counterparty (issue
# #5170), built and shipped as its own image for the same reason
# mock-oidc-idp is: a no-auth, any-caller identity-provider stand-in must not
# ship inside the released Eshu image. Same "own stage off builder, own image,
# must stay before Production stage" rules as mock-oidc-idp above.
FROM builder AS mock-github-builder
ARG SOURCE_DATE_EPOCH
RUN cd go \
    && export CGO_ENABLED=0 \
    && export GOFLAGS="-buildvcs=false" \
    && LDFLAGS="-s -w -buildid= -X github.com/eshu-hq/eshu/go/internal/buildinfo.Version=${ESHU_VERSION}" \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /mock-bin/eshu-mock-github ./cmd/mock-github

FROM ${ESHU_ALPINE_IMAGE} AS mock-github

# Same published-image security floors as mock-oidc-idp above (#12080).
RUN apk add --no-cache curl "c-ares>=1.34.9-r0" \
    "libssl3>=3.3.7-r2" "libcrypto3>=3.3.7-r2" \
    "musl>=1.2.5-r12" "musl-utils>=1.2.5-r12" "zlib>=1.4-r0" \
    "busybox>=1.37.0-r15" "busybox-binsh>=1.37.0-r15" "ssl_client>=1.37.0-r15"

COPY --from=mock-github-builder /mock-bin/ /usr/local/bin/

RUN adduser -D -u 10001 mock-github

EXPOSE 8080

USER mock-github

HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD curl -fsS http://localhost:8080/ || exit 1

CMD ["eshu-mock-github"]

# mock-saml-idp: E2E-only synthetic SAML 2.0 IdP (issue #11889), built and
# shipped as its own image for the same reason mock-oidc-idp is: a no-auth,
# any-caller identity-provider stand-in must not ship inside the released
# Eshu image. Same "own stage off builder, own image, must stay before
# Production stage" rules as mock-oidc-idp above.
FROM builder AS mock-saml-builder
ARG SOURCE_DATE_EPOCH
RUN cd go \
    && export CGO_ENABLED=0 \
    && export GOFLAGS="-buildvcs=false" \
    && LDFLAGS="-s -w -buildid= -X github.com/eshu-hq/eshu/go/internal/buildinfo.Version=${ESHU_VERSION}" \
    && xx-go build -trimpath -ldflags="${LDFLAGS}" -o /mock-bin/eshu-mock-saml-idp ./cmd/mock-saml-idp

FROM ${ESHU_ALPINE_IMAGE} AS mock-saml-idp

# Same published-image security floors as mock-oidc-idp above (#12080).
RUN apk add --no-cache curl "c-ares>=1.34.9-r0" \
    "libssl3>=3.3.7-r2" "libcrypto3>=3.3.7-r2" \
    "musl>=1.2.5-r12" "musl-utils>=1.2.5-r12" "zlib>=1.4-r0" \
    "busybox>=1.37.0-r15" "busybox-binsh>=1.37.0-r15" "ssl_client>=1.37.0-r15"

COPY --from=mock-saml-builder /mock-bin/ /usr/local/bin/

RUN adduser -D -u 10001 mock-saml-idp

EXPOSE 8080

USER mock-saml-idp

HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD curl -fsS http://localhost:8080/metadata || exit 1

CMD ["eshu-mock-saml-idp"]

# Production stage. MUST remain the last stage in this file — see the
# mock-oidc-idp comment above. It is named `runtime` because
# docker-publish.yml passes `no-cache-filters: runtime` to the image build.
FROM ${ESHU_ALPINE_IMAGE} AS runtime

# c-ares (a transitive libcurl dependency) is pinned to the patched build for
# CVE-2026-33630. libexpat is likewise pinned for CVE-2026-76956 and
# CVE-2026-76957, then raised to 2.10.0-r0 tracking the served version
# (#9947; was 2.9.0-r0 per #8505). libssl3/libcrypto3 (pulled in
# transitively by curl) are
# pinned for CVE-2026-45447 (OpenSSL PKCS7_verify use-after-free, #7315),
# then raised to 3.3.7-r2 for CVE-2026-75804 and CVE-2026-84782 (#7571).
# musl/musl-utils are held at 1.2.5-r12 for CVE-2026-107891 (HIGH) and zlib
# at 1.4-r0 for CVE-2026-85091 (HIGH); both arrive with the Alpine base at
# older builds and only the floors below force the patched versions in.
# busybox, busybox-binsh and ssl_client are held at 1.37.0-r15 for
# CVE-2026-140044 (HIGH); the base image ships them at r14.
#
# Three controls keep these packages current:
#   1. The version floors below are the fail-closed guard: the build fails if
#      the Alpine repo ever regresses below a patched version.
#   2. docker-publish.yml sets `no-cache-filters: runtime` on the image build,
#      so this stage skips the persistent type=gha layer cache and resolves
#      packages afresh on every publish, instead of reshipping an old layer.
#   3. scripts/verify-apk-floors.sh compares these floors with what the Alpine
#      repository serves and fails when a floor is stale. It runs on every PR
#      or merge-queue entry that touches this file, and daily on a schedule
#      (never on the publish run itself, so a stale floor cannot skip Trivy).
#
# openssh-client provides the `ssh` transport git execs for
# ESHU_GIT_AUTH_METHOD=ssh (#7762). Its libcrypto3 dependency is held by the
# floor above. scripts/verify-runtime-image-tools.sh asserts its
# REQUIRED_TOOLS list is present in the built image.
RUN apk add --no-cache git openssh-client curl "c-ares>=1.34.9-r0" \
    "libexpat>=2.11.0-r0" "libssl3>=3.3.7-r2" "libcrypto3>=3.3.7-r2" \
    "musl>=1.2.5-r12" "musl-utils>=1.2.5-r12" "zlib>=1.4-r0" \
    "busybox>=1.37.0-r15" "busybox-binsh>=1.37.0-r15" "ssl_client>=1.37.0-r15"

# Copy Go binaries
COPY --from=builder /go-bin/ /usr/local/bin/
# Removed in-tree MCP server replaced by the pinned satellite release (#9670):
# the E2E fresh stack starts this image with command
# ["/usr/local/bin/eshu-mcp-server"], so the satellite binary keeps its old
# path. Same contract the gate serves (scripts/lib/golden-corpus-host-helpers.sh).
COPY --from=mcp-satellite /eshu-mcp /usr/local/bin/eshu-mcp-server
# Removed in-tree API server replaced by the pinned standalone satellite
# release (#11453, #13260): the satellite binary keeps the old installed
# path, so existing `eshu-api` commands keep resolving and boot standalone
# without --core-base-url.
COPY --from=api-satellite /eshu-api /usr/local/bin/eshu-api
# Extracted Git repository parser/collector satellite (#13355, Wave 3A):
# invoked by pure-Go eshu-ingester, eshu-bootstrap-index, and
# eshu-collector-git over collector-sdk/v1alpha4 NDJSON streaming.
COPY --from=collector-git-satellite /usr/local/bin/eshu-collector-git-satellite /usr/local/bin/eshu-collector-git-satellite
# Release-image entrypoint (#11453, #13260): boots `eshu-api` standalone
# and strips retired --core-base-url flags (ignoring ESHU_CORE_BASE_URL) so
# legacy callers still boot cleanly; every other command execs untouched.
COPY scripts/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod +x /usr/local/bin/docker-entrypoint.sh

# Create the runtime user and writable working directories.
RUN adduser -D -u 10001 eshu \
    && mkdir -p /workspace /data/.eshu \
    && chown -R eshu:eshu /workspace /data

ENV HOME=/data
ENV ESHU_HOME=/data/.eshu

# Expose the shared admin/status and metrics ports used by the long-running
# runtime shapes in this image.
EXPOSE 8080 9464

WORKDIR /data
USER eshu
ENTRYPOINT ["docker-entrypoint.sh"]

# Health check. The satellite serves GET /health (shallow liveness) plus
# GET /readyz; it has no /healthz, so the probe uses /health.
HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD curl -fsS http://localhost:8080/health || exit 1

# Default command - the standalone API satellite behind the unchanged
# `eshu-api` path. Boots on :8080 with no --core-base-url flag required.
CMD ["eshu-api"]
