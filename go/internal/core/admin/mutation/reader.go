// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"database/sql"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
)

// NewCollectorFailureReader is not implemented yet.
func NewCollectorFailureReader(_ *sql.DB) apilibadmin.TerminalFailureReadStore {
	return nil
}

// CollectorFailureReadGrants is not implemented yet.
func CollectorFailureReadGrants() []Grant {
	return nil
}
