# Multi-stage build for the Eshu Console static web server (ghcr.io/eshu-hq/eshu-console).
#
# The frontend bundle (apps/console/dist) is built beforehand by `npm run console:build`
# on the CI runner (or locally) so this Dockerfile never pulls a Node base image from
# Docker Hub. The runtime stage is `FROM scratch` carrying only the static pure-Go
# server binary (CGO_ENABLED=0) and the compiled static assets, running as UID 65532.

ARG ESHU_GO_IMAGE=golang:1.26.11-alpine@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb

FROM --platform=$BUILDPLATFORM ${ESHU_GO_IMAGE} AS builder

ARG TARGETOS
ARG TARGETARCH
ARG ESHU_VERSION=dev

WORKDIR /build

COPY go/go.mod go/go.sum ./go/
COPY sdk/go/collector/go.mod ./sdk/go/collector/
COPY sdk/go/factschema/go.mod ./sdk/go/factschema/
COPY go/apilib/go.mod ./go/apilib/
COPY go/cmd/console/ ./go/cmd/console/
COPY go/internal/buildinfo/ ./go/internal/buildinfo/

RUN cd go \
    && CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH:-amd64}" \
       GOFLAGS="-buildvcs=false" \
       go build -trimpath \
       -ldflags="-s -w -buildid= -X github.com/eshu-hq/eshu/go/internal/buildinfo.Version=${ESHU_VERSION}" \
       -o /eshu-console ./cmd/console

FROM scratch AS console

LABEL org.opencontainers.image.title="eshu-console" \
      org.opencontainers.image.description="Static SPA web server for the Eshu Console" \
      org.opencontainers.image.source="https://github.com/eshu-hq/eshu"

COPY --from=builder /eshu-console /usr/local/bin/eshu-console
COPY apps/console/dist/ /srv/console/

USER 65532:65532

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/eshu-console"]
CMD ["-addr", ":8080", "-dist", "/srv/console"]
