// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// GoReachabilityFactFilter bounds cross-scope govulncheck evidence loading
// for Go impact findings (eshu-hq/eshu#10095). RepositoryIDs are the
// canonical repository ids from the pass's filter; the storage reader maps
// each to its go-reachability scope's active generation and skips ids that
// cannot name one, so this package never imports the collector scope
// contract.
type GoReachabilityFactFilter struct {
	RepositoryIDs []string
}

// JVMReachabilityFactFilter bounds active parser/SCIP evidence loading for
// Maven and Gradle impact findings.
type JVMReachabilityFactFilter struct {
	RepositoryIDs []string
	APIPackages   []string
}
