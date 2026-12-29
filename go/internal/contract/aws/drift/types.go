// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"database/sql"
)

// AWSCloudRuntimeDriftTx is the narrow transactional surface the drift writer
// needs: the insert-admission check, the versioned upsert, and the
// generation-authoritative retire commit atomically under one transaction.
type AWSCloudRuntimeDriftTx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	Commit() error
	Rollback() error
}

// AWSCloudRuntimeDriftWriteSupersededFailureClass classifies a write whose
// evidence-read watermark is older than one this (scope, generation) pair
// already admitted.
const AWSCloudRuntimeDriftWriteSupersededFailureClass = "aws_cloud_runtime_drift_write_superseded"

// AWSCloudRuntimeDriftStatePendingFailureClass classifies a pass deferred
// because a Terraform state_snapshot scope has not finished ingesting.
const AWSCloudRuntimeDriftStatePendingFailureClass = "aws_cloud_runtime_drift_state_pending"

// AWSCloudImageNodesNotReadyFailureClass classifies a cloud-image edge
// projection pass deferred because target endpoint nodes have not committed.
const AWSCloudImageNodesNotReadyFailureClass = "aws_cloud_image_nodes_not_ready"
