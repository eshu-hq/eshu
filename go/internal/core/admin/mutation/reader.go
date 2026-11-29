// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"database/sql"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// NewCollectorFailureReader returns the read-only collector terminal-failure
// store behind the two acknowledgement reads (eshu-hq/eshu-api#321 and #322):
// core's TerminalFailureAckStore with the projected instance source, so its
// role never reads collector_instances.configuration. It is built without a
// transaction beginner, so it cannot acknowledge. Its role holds
// CollectorFailureReadGrants.
//
// A nil db returns a literal nil, so apilib's nil-store 503 applies. The host
// owns any standby check: a hot standby may not yet show an acknowledgement
// a client just wrote.
func NewCollectorFailureReader(db *sql.DB) apilibadmin.TerminalFailureReadStore {
	if db == nil {
		return nil
	}
	return pgstorage.NewProjectedTerminalFailureAckStore(pgstorage.SQLDB{DB: db}, nil)
}

// collectorFailureReadGrants is the reader role's manifest: the projected
// instance reads, the failure list, and the acknowledgement list. It is
// SELECT only and never names actor_id_hash.
var collectorFailureReadGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "collector_instances", Privilege: PrivilegeSelect,
		Columns: collectorInstanceProjectionColumns(),
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "workflow_work_items", Privilege: PrivilegeSelect,
		Columns: workflowFailureColumns(),
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "collector_terminal_failure_acknowledgements", Privilege: PrivilegeSelect,
		Columns: []string{
			"acknowledged_at", "actor_class", "collector_instance_id", "collector_kind", "correlation_id",
			"failure_at", "failure_class", "reason", "scope_id", "work_item_id",
		},
	},
}

// CollectorFailureReadGrants returns the manifest of the collector-failure
// reader role, a standalone manifest like AuditAppendGrants rather than an
// Operation. The result is a deep copy.
func CollectorFailureReadGrants() []Grant {
	return cloneGrants(collectorFailureReadGrants)
}
