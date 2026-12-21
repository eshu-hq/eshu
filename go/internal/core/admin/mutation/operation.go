// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

// OperationID names one admin mutation operation. Each value equals the
// satellite's adminwrite operation name, so one string keys the satellite's
// pool configuration and this package's manifest.
type OperationID string

// Operation describes one admin mutation route and the least-privilege
// grants its writer role needs. It holds data only.
type Operation struct {
	// ID is the operation name shared with the satellite.
	ID OperationID
	// Method and Path are the route the operation's mount registers.
	Method string
	Path   string
	// Audits reports whether the handler appends governance audit events.
	// The audit rows go through a separate role; see AuditAppendGrants.
	Audits bool
	// Grants is the operation role's complete manifest.
	Grants []Grant
}

// operations lists only operations whose manifest has a live
// least-privilege proof. An operation with no proof has no row: an empty
// Grants list would read as "needs nothing".
var operations = []Operation{
	{
		ID:     WorkflowRetireUnclaimed,
		Method: "POST",
		Path:   "/api/v0/admin/workflow-retire-unclaimed",
		Audits: true,
		Grants: workflowRetireUnclaimedGrants,
	},
	{
		ID:     CollectorFailuresAcknowledge,
		Method: "POST",
		Path:   "/api/v0/admin/collector-failures/acknowledge",
		Audits: true,
		Grants: collectorFailuresAcknowledgeGrants,
	},
	{ID: Replay, Method: "POST", Path: "/api/v0/admin/replay", Audits: true, Grants: replayGrants},
	{ID: Reopen, Method: "POST", Path: "/api/v0/admin/reopen", Audits: true, Grants: reopenGrants},
	{ID: Refinalize, Method: "POST", Path: "/api/v0/admin/refinalize", Audits: false, Grants: refinalizeGrants},
	{
		ID:     RecoverGenerations,
		Method: "POST",
		Path:   "/api/v0/admin/recover-generations",
		Audits: true,
		Grants: recoverGenerationsGrants,
	},
	{ID: Backfill, Method: "POST", Path: "/api/v0/admin/backfill", Audits: true, Grants: backfillGrants},
	{ID: DeadLetter, Method: "POST", Path: "/api/v0/admin/dead-letter", Audits: true, Grants: deadLetterGrants},
	{ID: Skip, Method: "POST", Path: "/api/v0/admin/skip", Audits: true, Grants: skipGrants},
	{ID: Reindex, Method: "POST", Path: "/api/v0/admin/reindex", Audits: true, Grants: reindexGrants},
	{
		ID:     RepositoryRetirements,
		Method: "POST",
		Path:   "/api/v0/admin/repository-retirements",
		Audits: true,
		Grants: repositoryRetirementsGrants,
	},
	{
		ID:     ScopeRetirements,
		Method: "POST",
		Path:   "/api/v0/admin/scope-retirements",
		Audits: true,
		Grants: scopeRetirementsGrants,
	},
	{
		ID:     NVDBaselineTripClose,
		Method: "POST",
		Path:   "/api/v0/admin/nvd-baseline-trip/close",
		Audits: true,
		Grants: nvdBaselineTripCloseGrants,
	},
}

// Operations returns every operation with a proven manifest, in stable
// order. The result is a deep copy.
func Operations() []Operation {
	out := make([]Operation, len(operations))
	for i, op := range operations {
		op.Grants = cloneGrants(op.Grants)
		out[i] = op
	}
	return out
}
