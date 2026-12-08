module github.com/eshu-hq/eshu/tools/golangci-lint-eshu

go 1.26.5

// x/tools tracks the revision golangci-lint v2.13.0 vendors (v0.49.0):
// CVE-2026-56864/CVE-2026-56865 in golang.org/x/mod (fixed in v0.40.0,
// which requires x/tools v0.49.0 via MVS, plus x/sync v0.22.0). Keep in
// lockstep with tools/golangci-lint-filelength/go.mod and the test.yml
// golangci-lint pin: a plugin/host x/tools mismatch fails plugin.Open.
require golang.org/x/tools v0.49.0

require (
	golang.org/x/mod v0.40.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
)
