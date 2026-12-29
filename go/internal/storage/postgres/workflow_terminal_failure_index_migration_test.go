// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

const (
	// workflowTerminalFailureMigrationName is the migration definition name
	// of 211_workflow_work_items_failed_terminal_instance_idx.sql.
	workflowTerminalFailureMigrationName = "workflow_work_items_failed_terminal_instance_idx"
	// workflowTerminalFailureIndexName is the partial index that migration
	// builds; the live plan proof asserts the status read uses it.
	workflowTerminalFailureIndexName = "workflow_work_items_failed_terminal_instance_updated_idx"
)
