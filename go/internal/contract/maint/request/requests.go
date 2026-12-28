// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package request

import (
	"context"
	"fmt"
	"time"
)

// RequestState represents the lifecycle state of a scan or reindex request.
type RequestState string

const (
	// RequestStateIdle means no scan or reindex request is currently active.
	RequestStateIdle RequestState = "idle"
	// RequestStatePending means the request has been stored but not claimed.
	RequestStatePending RequestState = "pending"
	// RequestStateRunning means a runtime has claimed and started the request.
	RequestStateRunning RequestState = "running"
	// RequestStateCompleted means the claimed request finished successfully.
	RequestStateCompleted RequestState = "completed"
	// RequestStateFailed means the claimed request ended with an error.
	RequestStateFailed RequestState = "failed"
)

// Validate returns an error if the state is not a known value.
func (s RequestState) Validate() error {
	switch s {
	case RequestStateIdle, RequestStatePending, RequestStateRunning, RequestStateCompleted, RequestStateFailed:
		return nil
	default:
		return fmt.Errorf("unknown request state %q", s)
	}
}

// ScanRequest captures the current state of a scan lifecycle for one ingester.
type ScanRequest struct {
	Ingester    string
	State       RequestState
	RequestedAt time.Time
	ClaimedAt   time.Time
	CompletedAt time.Time
	Error       string
}

// ReindexRequest captures the current state of a reindex lifecycle for one ingester.
type ReindexRequest struct {
	Ingester    string
	State       RequestState
	RequestedAt time.Time
	ClaimedAt   time.Time
	CompletedAt time.Time
	Error       string
}

// StatusRequestStore provides the durable scan request lifecycle and the
// reindex watermark operations ported from the Python status_store_db.
type StatusRequestStore interface {
	// RequestScan transitions a scan request from idle to pending.
	RequestScan(ctx context.Context, ingester string, now time.Time) error

	// ClaimScanRequest transitions a pending scan to running.
	ClaimScanRequest(ctx context.Context, ingester string, now time.Time) (ScanRequest, error)

	// CompleteScanRequest transitions a running scan to completed or failed.
	CompleteScanRequest(ctx context.Context, ingester string, now time.Time, scanErr string) error

	// RequestReindex marks the reindex request pending and returns the stored
	// reindex watermark. The store stamps the watermark from its own clock and
	// never moves it backward; git ingester shards force a full re-parse of
	// every scope whose newest activated full generation is older than it.
	RequestReindex(ctx context.Context, ingester string) (time.Time, error)

	// GetScanState returns the current scan request state for one ingester.
	GetScanState(ctx context.Context, ingester string) (ScanRequest, error)

	// GetReindexState returns the current reindex request state for one ingester.
	GetReindexState(ctx context.Context, ingester string) (ReindexRequest, error)
}
