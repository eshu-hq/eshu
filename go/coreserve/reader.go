// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"database/sql"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// NewCollectorFailureReader returns core's read-only collector
// terminal-failure store behind the two acknowledgement reads
// (eshu-hq/eshu-api#321 and #322). It is core's projected store, so its
// role never reads collector_instances.configuration, and it carries core's
// bounded failure-class vocabulary, so a host keeps no copy of it. It cannot
// acknowledge. Its role holds CollectorFailureReadGrants.
//
// A nil db returns a literal nil interface, so apilib's nil-store 503
// applies. The host owns any standby check: a hot standby may not yet show
// an acknowledgement a client just wrote.
func NewCollectorFailureReader(db *sql.DB) apilibadmin.TerminalFailureReadStore {
	return mutation.NewCollectorFailureReader(db)
}

// CollectorFailureReadGrants returns the manifest of the collector-failure
// reader role: schema USAGE plus column SELECT on collector_instances,
// workflow_work_items, and collector_terminal_failure_acknowledgements,
// never actor_id_hash. It is a standalone manifest like
// GovernanceAuditAppendGrants, not an operation; add
// AdminMutationSchemaProbeGrants to probe that role. The result is a deep
// copy.
func CollectorFailureReadGrants() []AdminMutationGrant {
	return mutation.CollectorFailureReadGrants()
}
