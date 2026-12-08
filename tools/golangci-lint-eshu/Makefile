# Build the eshu Go plugin consumed by golangci-lint via
# linters.settings.custom.{eshuclock,eshunolint,eshuexhaustive}.path
# in go/.golangci.yml. Same build contract as
# tools/golangci-lint-filelength/Makefile: -buildmode=plugin needs
# CGO, and the golang.org/x/tools pin in go.mod must match the pinned
# golangci-lint release. The .so is a build artifact, not versioned.
.PHONY: build test clean

GO        ?= go
PLUGIN    ?= eshu.so
CGO_FLAG  ?= CGO_ENABLED=1

build:
	$(CGO_FLAG) $(GO) build -buildmode=plugin -o $(PLUGIN) .

test:
	$(GO) test ./...

clean:
	rm -f $(PLUGIN)
