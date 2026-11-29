// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Deps carries what one operation's mount needs. Every field is optional.
type Deps struct {
	// DB is this operation's own writer pool, connected as a role that holds
	// the operation's manifest. Nil still mounts the route; a shared
	// principal then gets core's 503 "admin store not configured".
	DB *sql.DB
	// Audit appends governance audit events through the separate audit
	// role. It must be a literal nil or a working appender: nil turns audit
	// off as in core, and a typed-nil pointer panics at request time.
	Audit query.GovernanceAuditAppender
	// Instruments carries the existing store counters to the host's meter
	// provider. Nil keeps the store uninstrumented; the log line remains.
	Instruments *telemetry.Instruments
}
