module github.com/eshu-hq/eshu/tools/golangci-lint-eshu

go 1.26.5

// Pinned to the exact revision golangci-lint v2.12.2 vendors; see
// tools/golangci-lint-filelength/go.mod for why the pin must stay in lockstep.
require golang.org/x/tools v0.44.0

require (
	golang.org/x/mod v0.35.0 // indirect
	golang.org/x/sync v0.20.0 // indirect
)
