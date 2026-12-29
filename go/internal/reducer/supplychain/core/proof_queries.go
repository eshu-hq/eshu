// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// Proof seams (#10880 PR-C1). The live proofs of the supports-backed reads run in
// the storage package, which cannot see this package's unexported statements.
// These functions hand them the statement text and nothing else: no connection, no
// behavior. They exist so a live equality proof runs the statements the writer runs,
// not a copy. Product code does not call them.

// ProofStoredFindingsQuery returns the supports-backed stored read the writer runs
// (arguments $1 scope id, $2 generation id). It selects the legacy read's fourteen
// columns plus a fifteenth, the boolean fallback flag the meter of #11415 counts
// (true when the support's own stable key is NULL); a live proof scans fifteen.
func ProofStoredFindingsQuery() string { return writer.ListStoredSupplyChainImpactFindingsQuery }

// ProofRecoveryCVEIDsQuery returns the three-leg recovery read of the CVE ids
// (arguments $1 scope id, $2 generation id).
func ProofRecoveryCVEIDsQuery() string { return writer.ListSupplyChainImpactCVEIDsQuery }

// ProofRecoveryGroupIDsQuery returns the three-leg recovery read of the advisory
// group ids (arguments $1 scope id, $2 generation id).
func ProofRecoveryGroupIDsQuery() string { return writer.ListSupplyChainImpactGroupIDsQuery }

// ProofRecoveryCVEIDsFactsLegQuery returns the previous recovery statement, byte
// identical, which is also the third leg of ProofRecoveryCVEIDsQuery.
func ProofRecoveryCVEIDsFactsLegQuery() string {
	return writer.ListSupplyChainImpactCVEIDsFactsLegQuery
}

// ProofRecoveryGroupIDsFactsLegQuery returns the previous group-id recovery
// statement, the third leg of ProofRecoveryGroupIDsQuery.
func ProofRecoveryGroupIDsFactsLegQuery() string {
	return writer.ListSupplyChainImpactGroupIDsFactsLegQuery
}
