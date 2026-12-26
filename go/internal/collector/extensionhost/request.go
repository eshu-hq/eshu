// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// executionDeadline computes the deadline enforced on the satellite run and
// shipped on Request.Claim.Deadline (#12854). When MaxExecutionDuration is
// configured (> 0), execution is bounded by now + MaxExecutionDuration rather
// than the short dispatch-time claim lease TTL (which ClaimedService renews
// via background heartbeats). When MaxExecutionDuration is zero, legacy
// item.LeaseExpiresAt bounding applies. In both cases a tighter parent context
// deadline always wins, and the second return value reports whether the
// MaxExecutionDuration ceiling itself is the active bound.
func (s *Source) executionDeadline(ctx context.Context, item workflow.WorkItem, now time.Time) (time.Time, bool) {
	deadline := item.LeaseExpiresAt.UTC()
	usedMaxExec := false
	if s.maxExecutionDuration > 0 {
		deadline = now.UTC().Add(s.maxExecutionDuration)
		usedMaxExec = true
	}
	if parentDeadline, ok := ctx.Deadline(); ok && parentDeadline.Before(deadline) {
		return parentDeadline.UTC(), false
	}
	return deadline, usedMaxExec
}

// withExecutionDeadline derives the runner context bounded by deadline. When
// usedMaxExec is true, expiry carries ErrExecutionTimeout as the cancel cause
// so host abort classification distinguishes MaxExecutionDuration expiry from
// legacy lease deadlines or tighter parent context deadlines (#12854).
func withExecutionDeadline(ctx context.Context, deadline time.Time, usedMaxExec bool) (context.Context, context.CancelFunc) {
	if usedMaxExec {
		return context.WithDeadlineCause(ctx, deadline, ErrExecutionTimeout)
	}
	return context.WithDeadline(ctx, deadline)
}

// requestForWorkItemWithDeadline builds the satellite request for an
// already-claimed work item with an explicit execution deadline. When a scope
// query resolver is configured it delivers the run's requested_scope_set entry
// on the claim (eshu-hq/eshu#9432); a resolver error fails the claim before
// the satellite launches. Without a resolver the claim carries no scope
// queries, byte-identical to the legacy shape old satellites read. A
// configured derived target resolver adds the claim's target to its own config
// clone under HostDerivedTargetKey; its errors classify the same way.
func (s *Source) requestForWorkItemWithDeadline(ctx context.Context, item workflow.WorkItem, deadline time.Time) (Request, error) {
	request, _, err := s.buildRequestWithDeadline(ctx, item, deadline)
	return request, err
}

func (s *Source) buildRequestWithDeadline(ctx context.Context, item workflow.WorkItem, deadline time.Time) (Request, scopeCursorLookup, error) {
	var transport collector.ResolvedScopeTransport
	if s.scopeQueryResolver != nil {
		resolved, err := s.scopeQueryResolver(ctx, item)
		if err != nil {
			return Request{}, scopeCursorLookup{}, fmt.Errorf("%w: %w", ErrScopeQueryResolve, err)
		}
		transport = resolved
	}
	config := cloneConfig(s.config)
	if s.derivedTargetResolver != nil {
		target, err := s.derivedTargetResolver(ctx, item)
		if err != nil {
			return Request{}, scopeCursorLookup{}, fmt.Errorf("%w: %w", ErrDerivedTargetResolve, err)
		}
		if target != nil {
			if config == nil {
				config = make(map[string]any, 1)
			}
			config[HostDerivedTargetKey] = target
		}
	}
	cursorLookup, cursorConfig, err := s.loadScopeCursor(ctx, item)
	if err != nil {
		return Request{}, scopeCursorLookup{}, err
	}
	if cursorConfig != nil {
		if config == nil {
			config = make(map[string]any, 1)
		}
		config[HostScopeCursorKey] = cursorConfig
	}
	return Request{
		ProtocolVersion: s.contract.ProtocolVersion,
		Claim: sdkcollector.Claim{
			ComponentID:   s.manifest.Metadata.ID,
			InstanceID:    s.collectorInstanceID,
			CollectorKind: string(item.CollectorKind),
			SourceSystem:  item.SourceSystem,
			Scope: sdkcollector.Scope{
				ID:   item.ScopeID,
				Kind: string(effectiveExtensionScopeKind(s.scopeKind, item.CollectorKind, item.ScopeID)),
			},
			SourceRunID:  item.SourceRunID,
			GenerationID: item.GenerationID,
			WorkItemID:   item.WorkItemID,
			FencingToken: strconv.FormatInt(item.CurrentFencingToken, 10),
			Attempt:      item.AttemptCount,
			Deadline:     deadline.UTC(),
			ConfigHandle: s.configHandle,
			// The resolver returns the zero transport for every scope
			// without transport, so omitempty keeps the wire
			// byte-identical to the legacy claim on all non-sharded
			// claims.
			ScopeQueries: transport.Queries,
			ScopeCVEIDs:  transport.CVEIDs,
		},
		Contract: s.contract,
		Config:   config,
	}, cursorLookup, nil
}

func validateReturnedClaim(want sdkcollector.Claim, got sdkcollector.Claim) error {
	if got.ComponentID != want.ComponentID ||
		got.InstanceID != want.InstanceID ||
		got.CollectorKind != want.CollectorKind ||
		got.SourceSystem != want.SourceSystem ||
		got.Scope.ID != want.Scope.ID ||
		got.Scope.Kind != want.Scope.Kind ||
		got.SourceRunID != want.SourceRunID ||
		got.GenerationID != want.GenerationID ||
		got.WorkItemID != want.WorkItemID ||
		got.FencingToken != want.FencingToken ||
		got.Attempt != want.Attempt ||
		!got.Deadline.Equal(want.Deadline) ||
		got.ConfigHandle != want.ConfigHandle ||
		!slices.Equal(got.ScopeQueries, want.ScopeQueries) ||
		!slices.Equal(got.ScopeCVEIDs, want.ScopeCVEIDs) {
		return fmt.Errorf("extension returned claim identity that does not match host claim")
	}
	return nil
}
