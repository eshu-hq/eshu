# Multi-stage build for the Eshu core image (Go-only). Three stages:
# `xx` (cross-compilation helpers), `builder` (the 12 core binaries), and
# `runtime` (the shipped image). This image ships only the 12 core
# binaries built below; satellites (eshu-mcp, eshu-api,
# eshu-collector-git) and the E2E mock IdPs are published as their own
# images and are mounted or run alongside by the deployment, never
# bundled here.

ARG ESHU_XX_IMAGE=tonistiigi/xx:1.5.0@sha256:0c6a569797744e45955f39d4f7538ac344bfb7ebf0a54006a0a4297b153ccf0f
ARG ESHU_GO_IMAGE=golang:1.26.12-alpine@sha256:e48d0fb2a2d1aa6959b08cc4424ac6ec0f166af3812b6beec13b56dfc401c674
ARG ESHU_ALPINE_IMAGE=alpine:3.21@sha256:48b0309ca019d89d40f670aa1bc06e426dc0931948452e8491e3d65087abc07d

# xx provides cross-compilation helpers (xx-go sets GOOS and GOARCH for
# TARGETPLATFORM). Using --platform=$BUILDPLATFORM throughout avoids running
# Go 1.26 under QEMU amd64 emulation, which causes runtime crashes on arm64
# hosts.
FROM --platform=$BUILDPLATFORM ${ESHU_XX_IMAGE} AS xx

FROM --platform=$BUILDPLATFORM ${ESHU_GO_IMAGE} AS builder
COPY --from=xx /usr/bin/xx-* /usr/bin/

ARG TARGETPLATFORM
ARG ESHU_VERSION=dev
# SOURCE_DATE_EPOCH is an optional BuildKit ARG for reproducible image
# metadata and build timestamps. Keep it as a plain ARG rather than an
# unconditional ENV so an unset build arg stays unset in RUN environments
# instead of materializing an empty string.
ARG SOURCE_DATE_EPOCH

# git for module fetches; all 12 core binaries compile pure-Go with
# CGO_ENABLED=0 (tree-sitter/CGO parsing lives in the out-of-tree
# eshu-collector-git satellite, provided externally at deploy time).
RUN apk add --no-cache git

WORKDIR /build

# Download modules natively (avoids QEMU + Go 1.26 TLS/crypto panics).
COPY go/go.mod go/go.sum ./go/
RUN cd go && GONOSUMDB='*' GONOSUMCHECK='*' go mod download

# Copy Go source.
COPY go/ ./go/

# Build all 12 core Go binaries pure-Go (CGO_ENABLED=0). xx-go sets GOOS
# and GOARCH for the target platform; tree-sitter/CGO parsing lives in
# the out-of-tree eshu-collector-git satellite, which the deployment
# mounts and points ESHU_COLLECTOR_GIT_SATELLITE_BINARY at.
# go/cmd/core-api builds the headless eshu-core-api binary, this image's
# default command; the HTTP API and MCP servers are separate satellite
# images, not built or bundled here.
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

# Production stage. It is named `runtime` because docker-publish.yml
# passes `no-cache-filters: runtime` to the image build.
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

# Copy the 12 core Go binaries. Nothing else is bundled: satellites and
# mock IdPs ship as their own images.
COPY --from=builder /go-bin/ /usr/local/bin/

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

# Health check. eshu-core-api serves GET /health unconditionally
# (shallow liveness), so the probe uses /health.
HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD curl -fsS http://localhost:8080/health || exit 1

# Default command - the headless core API daemon. Boots on :8080.
CMD ["eshu-core-api"]
