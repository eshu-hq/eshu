// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// Admin mutation foundation (v0.3.0): the per-operation mount inputs, the
// least-privilege manifest types, and the operation registry over
// internal/core/admin/mutation. Identity aliases only.
type (
	// AdminMutationDeps carries what one admin mutation mount needs. Every
	// field is optional. DB is the operation's own writer pool, connected
	// as a role that holds the operation's manifest; a nil DB still mounts
	// the route and a shared principal then gets 503 "admin store not
	// configured". Audit must be a literal nil or a working appender built
	// with NewGovernanceAuditAppender over NewGovernanceAuditStore: nil
	// turns audit off, and a typed-nil pointer panics at request time.
	// Instruments carries core's existing store counters to the host's
	// meter provider; build it with NewInstruments.
	AdminMutationDeps = mutation.Deps
	// AdminMutationGrant is one privilege on one database object, the
	// unit a least-privilege role is built from. Its Statement method
	// renders the row as one GRANT statement to a role and runs no SQL.
	// RetiredBy names the migration whose application makes the row
	// unnecessary; the row still renders.
	AdminMutationGrant = mutation.Grant
	// AdminMutationPrivilege is the PostgreSQL privilege keyword a grant
	// row carries.
	AdminMutationPrivilege = mutation.Privilege
	// AdminMutationObjectKind is the kind of object a grant row targets.
	AdminMutationObjectKind = mutation.ObjectKind
	// AdminMutationOperation describes one admin mutation route (ID,
	// Method, Path, Audits) and the complete grant manifest of its writer
	// role.
	AdminMutationOperation = mutation.Operation
	// AdminMutationOperationID names one admin mutation operation. Each
	// value equals the eshu-api operation name, so one string keys the
	// host's pool configuration and the manifest.
	AdminMutationOperationID = mutation.OperationID
)

// AdminMutationPrivilege values the current manifests use.
const (
	// AdminMutationPrivilegeUsage is schema USAGE.
	AdminMutationPrivilegeUsage = mutation.PrivilegeUsage
	// AdminMutationPrivilegeSelect is column-level SELECT.
	AdminMutationPrivilegeSelect = mutation.PrivilegeSelect
	// AdminMutationPrivilegeInsert is column-level INSERT.
	AdminMutationPrivilegeInsert = mutation.PrivilegeInsert
	// AdminMutationPrivilegeUpdate is column-level UPDATE.
	AdminMutationPrivilegeUpdate = mutation.PrivilegeUpdate
)

// AdminMutationObjectKind values a grant row may target.
const (
	// AdminMutationObjectSchema targets a schema; the row names no table
	// and no columns.
	AdminMutationObjectSchema = mutation.ObjectSchema
	// AdminMutationObjectTable targets a table and names its columns.
	AdminMutationObjectTable = mutation.ObjectTable
)

// AdminMutationWorkflowRetireUnclaimed is the never-claimed workflow work
// item retirement (eshu-hq/eshu-api#336), POST
// /api/v0/admin/workflow-retire-unclaimed.
const AdminMutationWorkflowRetireUnclaimed = mutation.WorkflowRetireUnclaimed

// AdminMutationOperations returns every admin mutation operation whose
// manifest has a live least-privilege proof, in stable order. v0.3.0 lists
// only AdminMutationWorkflowRetireUnclaimed. The result is a deep copy.
func AdminMutationOperations() []AdminMutationOperation {
	return mutation.Operations()
}

// GovernanceAuditAppendGrants returns the manifest of the governance audit
// role, which is separate from every operation role: the pool behind
// NewGovernanceAuditStore connects as it. Add AdminMutationSchemaProbeGrants
// to probe that role. The result is a deep copy.
func GovernanceAuditAppendGrants() []AdminMutationGrant {
	return mutation.AuditAppendGrants()
}

// MountAdminWorkflowRetireUnclaimed registers core's own POST
// /api/v0/admin/workflow-retire-unclaimed route on mux, behind core's
// shared-principal guard and backed by core's Postgres admin store over
// deps.DB. It adds no SQL, auth, or telemetry of its own.
//
// The guard answers 503 when the request context carries no auth context
// (the host did not wire authentication) and 403 for any principal other
// than the shared admin principal, which a host sets with
// ContextWithSharedAuthContext after it authenticates the shared token. A
// nil mux is an error and registers nothing. Mounting twice on one mux
// panics in http.ServeMux.
func MountAdminWorkflowRetireUnclaimed(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountWorkflowRetireUnclaimed(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
