// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

var nonTerminalRunStatuses = []workflow.RunStatus{
	workflow.RunStatusCollectionPending,
	workflow.RunStatusCollectionActive,
	workflow.RunStatusCollectionComplete,
	workflow.RunStatusReducerConverging,
}

// openRunIndex indexes non-terminal runs by exact RunID and by
// (collectorKind, instanceID, scopeID) extracted from RequestedScopeSet.
type openRunIndex struct {
	runIDs map[string]struct{}
	scopes map[openScopeKey]struct{}
}

type openScopeKey struct {
	collectorKind scope.CollectorKind
	instanceID    string
	scopeID       string
}

func (idx *openRunIndex) hasRun(runID string) bool {
	if idx == nil {
		return false
	}
	_, ok := idx.runIDs[strings.TrimSpace(runID)]
	return ok
}

func (idx *openRunIndex) hasScope(kind scope.CollectorKind, instanceID, scopeID string) bool {
	if idx == nil {
		return false
	}
	_, ok := idx.scopes[openScopeKey{
		collectorKind: kind,
		instanceID:    strings.TrimSpace(instanceID),
		scopeID:       strings.TrimSpace(scopeID),
	}]
	return ok
}

type requestedScopeSetDoc struct {
	CollectorInstanceID string   `json:"collector_instance_id"`
	ScopeID             string   `json:"scope_id"`
	ScopeIDs            []string `json:"scope_ids"`
	Targets             []struct {
		ScopeID string `json:"scope_id"`
	} `json:"targets"`
	Host *struct {
		Scope struct {
			ID string `json:"id"`
		} `json:"scope"`
	} `json:"host"`
}

func (s *WorkflowSubmitter) loadOpenRuns(ctx context.Context) (*openRunIndex, error) {
	idx := &openRunIndex{
		runIDs: make(map[string]struct{}),
		scopes: make(map[openScopeKey]struct{}),
	}
	for _, status := range nonTerminalRunStatuses {
		cursor := ""
		seenCursors := make(map[string]struct{})
		for pageNum := 0; ; pageNum++ {
			if pageNum >= s.cfg.MaxOpenRunPages {
				return nil, fmt.Errorf(
					"%w: open-run pagination cap (%d pages) exceeded for status %q",
					ErrClaimPlaneUnavailable, s.cfg.MaxOpenRunPages, status,
				)
			}
			page, err := s.client.ListRuns(ctx, status, s.cfg.OpenRunPageLimit, cursor)
			if err != nil {
				return nil, fmt.Errorf("%w: list runs (%s): %w", ErrClaimPlaneUnavailable, status, err)
			}
			for _, run := range page.Runs {
				indexOpenRun(idx, run)
			}
			next := strings.TrimSpace(page.NextCursor)
			if next == "" {
				break
			}
			if _, loop := seenCursors[next]; loop {
				return nil, fmt.Errorf(
					"%w: list runs (%s) cursor loop detected",
					ErrClaimPlaneUnavailable, status,
				)
			}
			seenCursors[next] = struct{}{}
			cursor = next
		}
	}
	return idx, nil
}

func indexOpenRun(idx *openRunIndex, run workflow.Run) {
	runID := strings.TrimSpace(run.RunID)
	if runID != "" {
		idx.runIDs[runID] = struct{}{}
	}
	collectorKind := scope.CollectorKind(strings.TrimSpace(run.RequestedCollector))
	raw := strings.TrimSpace(run.RequestedScopeSet)
	if raw == "" {
		return
	}
	var doc requestedScopeSetDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return
	}
	instanceID := strings.TrimSpace(doc.CollectorInstanceID)
	if instanceID == "" {
		instanceID = instanceIDFromRunID(collectorKind, runID)
	}
	if collectorKind == "" || instanceID == "" {
		return
	}
	addScope := func(scopeID string) {
		scopeID = strings.TrimSpace(scopeID)
		if scopeID == "" {
			return
		}
		idx.scopes[openScopeKey{
			collectorKind: collectorKind,
			instanceID:    instanceID,
			scopeID:       scopeID,
		}] = struct{}{}
	}
	addScope(doc.ScopeID)
	for _, scopeID := range doc.ScopeIDs {
		addScope(scopeID)
	}
	for _, target := range doc.Targets {
		addScope(target.ScopeID)
	}
	if doc.Host != nil {
		addScope(doc.Host.Scope.ID)
	}
}

// instanceIDFromRunID extracts the instance segment from canonical
// "<collector_kind>:<instance_id>:<trigger>:<plan_key>" run IDs when
// RequestedScopeSet omits collector_instance_id.
func instanceIDFromRunID(kind scope.CollectorKind, runID string) string {
	prefix := strings.TrimSpace(string(kind)) + ":"
	if prefix == ":" || !strings.HasPrefix(runID, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(runID, prefix)
	instanceID, _, ok := strings.Cut(rest, ":")
	if !ok {
		return ""
	}
	return strings.TrimSpace(instanceID)
}
