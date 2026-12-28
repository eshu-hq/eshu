// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"context"
	"errors"
	"time"

	requestcontract "github.com/eshu-hq/eshu/go/internal/contract/maint/request"
)

// ReindexIngesterRepository is the only ingester name POST
// /api/v0/admin/reindex accepts and the row every git ingester shard reads
// its reindex watermark from (#7620).
const ReindexIngesterRepository = "repository"

// RequestState aliases the Layer 0 contract definition.
type RequestState = requestcontract.RequestState

// Request state constants aliasing the Layer 0 definitions.
const (
	RequestStateIdle      = requestcontract.RequestStateIdle
	RequestStatePending   = requestcontract.RequestStatePending
	RequestStateRunning   = requestcontract.RequestStateRunning
	RequestStateCompleted = requestcontract.RequestStateCompleted
	RequestStateFailed    = requestcontract.RequestStateFailed
)

// ScanRequest aliases the Layer 0 contract definition.
type ScanRequest = requestcontract.ScanRequest

// ReindexRequest aliases the Layer 0 contract definition.
type ReindexRequest = requestcontract.ReindexRequest

// StatusRequestStore aliases the Layer 0 contract port.
type StatusRequestStore = requestcontract.StatusRequestStore

// StatusRequestHandler manages scan lifecycle transitions and reindex
// watermark requests.
type StatusRequestHandler struct {
	store StatusRequestStore
}

// NewStatusRequestHandler constructs a handler with the given store.
func NewStatusRequestHandler(store StatusRequestStore) (*StatusRequestHandler, error) {
	if store == nil {
		return nil, errors.New("status request store is required")
	}
	return &StatusRequestHandler{store: store}, nil
}

// RequestScan initiates a scan request for the given ingester.
func (h *StatusRequestHandler) RequestScan(ctx context.Context, ingester string) error {
	if ingester == "" {
		return errors.New("ingester name is required")
	}
	return h.store.RequestScan(ctx, ingester, time.Now().UTC())
}

// ClaimScan claims a pending scan request for the given ingester.
func (h *StatusRequestHandler) ClaimScan(ctx context.Context, ingester string) (ScanRequest, error) {
	if ingester == "" {
		return ScanRequest{}, errors.New("ingester name is required")
	}
	return h.store.ClaimScanRequest(ctx, ingester, time.Now().UTC())
}

// CompleteScan marks a running scan as completed or failed.
func (h *StatusRequestHandler) CompleteScan(ctx context.Context, ingester string, scanErr string) error {
	if ingester == "" {
		return errors.New("ingester name is required")
	}
	return h.store.CompleteScanRequest(ctx, ingester, time.Now().UTC(), scanErr)
}

// RequestReindex records a reindex request for the given ingester and returns
// the stored reindex watermark that ingesters compare full generations against.
func (h *StatusRequestHandler) RequestReindex(ctx context.Context, ingester string) (time.Time, error) {
	if ingester == "" {
		return time.Time{}, errors.New("ingester name is required")
	}
	return h.store.RequestReindex(ctx, ingester)
}
