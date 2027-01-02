# Role-chain pilot image: a static pure-Go binary on a distroless non-root
# base. It needs no writable path, no network, and no capability, so it runs
# under the host's --read-only --network none --cap-drop ALL sandbox as is.
FROM golang:1.26.12-alpine@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/iam-role-chain ./cmd/iam-role-chain

# Base digest shared with templates/collector; re-pin both together.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/iam-role-chain /usr/local/bin/iam-role-chain
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/iam-role-chain"]
