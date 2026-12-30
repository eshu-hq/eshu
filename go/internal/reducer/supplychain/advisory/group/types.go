// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import contractadvisory "github.com/eshu-hq/eshu/go/internal/contract/model/advisory"

// Edge is one advisory-group membership: the repository and package the
// advisory covers, with the package ecosystem and PURL the edge stamps.
// RepositoryID is the canonical repository id (for example
// "repository:<slug>"); PackageID is the package identity within that
// repository. The (RepositoryID, PackageID) pair is the edge identity the
// graph writer MERGEs on.
type Edge = contractadvisory.Edge

// Group is one reconciled advisory group: the advisories that cover the
// same membership, and the membership edges themselves. ID is the unprefixed
// group id stored on the AdvisoryGroup node. CVEIDs and AdvisoryIDs are the
// CVE and provider advisory identifiers the node carries; Edges is the full
// membership the writer reconciles, including stale-edge retraction.
type Group = contractadvisory.Group

// WriteStats counts what one ReconcileAdvisoryGroup call changed, summed
// from the driver result summaries of every statement it executed. A
// no-change reconcile reports zeros; a statement the executor did not report
// counters for contributes nothing.
type WriteStats = contractadvisory.WriteStats
