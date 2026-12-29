// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"

// ErrCloudAdmissionUndrained is the sentinel the #6887 cloud-resource
// live-check wraps when some scope's active generation still has a
// nonterminal cloud_inventory_admission work item. reducer_cloud_resource_identity
// is reducer output written by that separate, unfenced work item, so until it
// drains the scope has no admission rows for its active generation and every
// uid it still holds would read dead to another scope's retract. The check
// refuses to prove death instead. The storage layer wraps this sentinel with
// the scopes it found; the reducer handler classifies it as a non-counting
// readiness miss (CloudAdmissionNotReadyFailureClass) so the durable queue
// retries the intent without eroding its attempt budget. It lives in this
// package because storage/postgres raises it and internal/reducer inspects
// it, and neither may import the other.
var ErrCloudAdmissionUndrained = contractdomain.ErrCloudAdmissionUndrained

// CloudResourceNodeRetracter deletes globally-dead CloudResource node uids
// under the owner-ledger gate (graphowner.CloudResourceRetracter in
// production). Implementations MUST be idempotent by uid — handlers call it on
// every attempt including retries and replays — and MUST only delete uids the
// global live-check proved dead in every scope, never a per-scope subset. A
// nil retracter skips the retract.
type CloudResourceNodeRetracter = contractdomain.CloudResourceNodeRetracter

// ScopedCloudResourceNodeRetracter is an optional extension of
// CloudResourceNodeRetracter that receives the retracting scope ID so the
// admission-drain fence can scope its readiness check to the retracting
// provider and account boundary instead of stalling on unrelated providers or
// accounts. Callers fall back to CloudResourceNodeRetracter when a retracter
// does not implement this interface.
type ScopedCloudResourceNodeRetracter = contractdomain.ScopedCloudResourceNodeRetracter

// CloudAdmissionFenceScope derives the provider token and optional canonical
// account/project scope prefix for the #6887 cloud-resource admission-drain
// fence from the caller's evidenceSource and scopeID.
//
// CloudResource UIDs are partitioned by cloud provider and, for canonical
// account/project-qualified resource IDs, by account, project, or subscription
// boundary, so an undrained AWS account admission cannot satisfy a Cloudflare
// resource or a different AWS account's canonical resource. When neither
// evidenceSource nor scopeID maps to a known provider, both return values are
// empty so the fence fails closed to the global check.
var CloudAdmissionFenceScope = contractdomain.CloudAdmissionFenceScope

// CloudAdmissionNotReadyFailureClass identifies an in-handler readiness-gate
// miss on the #6887 cloud-resource retract: the live-check found an
// active-generation cloud_inventory_admission work item still nonterminal
// (see ErrCloudAdmissionUndrained) and refused to prove death, so the whole
// materialization intent defers.
const CloudAdmissionNotReadyFailureClass = contractdomain.CloudAdmissionNotReadyFailureClass

// ClassifyCloudRetractError maps a retract failure to the queue's readiness
// vocabulary: an error wrapping ErrCloudAdmissionUndrained becomes a Retryable,
// non-counting readiness error that still unwraps to the sentinel; any other
// error is returned unchanged.
var ClassifyCloudRetractError = contractdomain.ClassifyCloudRetractError
