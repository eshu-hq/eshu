// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	defaultOpenRunPageSize = 200
	defaultMaxOpenRunPages = 50
)

// ErrOpenRunPageCapExceeded reports that ClaimPlane.ListRuns returned more
// non-terminal run pages than the configured fail-closed page cap. Planning
// halts for the tick rather than admitting work against an incomplete open-run
// view.
var ErrOpenRunPageCapExceeded = errors.New("derived planner open-run page cap exceeded")

// nonTerminalRunStatuses lists every workflow run status that still holds open
// collection or downstream convergence work.
var nonTerminalRunStatuses = []workflow.RunStatus{
	workflow.RunStatusCollectionPending,
	workflow.RunStatusCollectionActive,
	workflow.RunStatusCollectionComplete,
	workflow.RunStatusReducerConverging,
}

type openScopeKey struct {
	collectorKind scope.CollectorKind
	instanceID    string
	scopeID       string
}

// OpenRunIndex is a bounded point-in-time snapshot of non-terminal runs
// reported by the workflow.v1 claim plane. It answers both full open-run
// deduplication (all non-terminal statuses) and active-collection in-flight
// probes (collection_pending and collection_active).
type OpenRunIndex struct {
	runs                 map[string]workflow.RunStatus
	openScopes           map[openScopeKey]struct{}
	collectionOpenScopes map[openScopeKey]struct{}
	totalRuns            int
}

// NewOpenRunIndex builds an OpenRunIndex from an explicit slice of runs.
// Production ticks build it via loadOpenRunIndex; tests use this directly.
func NewOpenRunIndex(runs []workflow.Run) OpenRunIndex {
	idx := OpenRunIndex{
		runs:                 make(map[string]workflow.RunStatus, len(runs)),
		openScopes:           make(map[openScopeKey]struct{}),
		collectionOpenScopes: make(map[openScopeKey]struct{}),
	}
	for _, run := range runs {
		idx.recordRun(run)
	}
	return idx
}

func loadOpenRunIndex(
	ctx context.Context,
	plane ClaimPlane,
	pageSize int,
	maxPages int,
) (OpenRunIndex, error) {
	if pageSize <= 0 {
		pageSize = defaultOpenRunPageSize
	}
	if maxPages <= 0 {
		maxPages = defaultMaxOpenRunPages
	}
	idx := OpenRunIndex{
		runs:                 make(map[string]workflow.RunStatus),
		openScopes:           make(map[openScopeKey]struct{}),
		collectionOpenScopes: make(map[openScopeKey]struct{}),
	}
	pagesRead := 0
	for _, status := range nonTerminalRunStatuses {
		cursor := ""
		seenCursors := make(map[string]struct{})
		for {
			pagesRead++
			if pagesRead > maxPages {
				return OpenRunIndex{}, fmt.Errorf("%w: exceeded %d pages while listing %s runs",
					ErrOpenRunPageCapExceeded, maxPages, status)
			}
			page, err := plane.ListRuns(ctx, status, pageSize, cursor)
			if err != nil {
				return OpenRunIndex{}, fmt.Errorf("list open runs (%s): %w", status, err)
			}
			for _, run := range page.Runs {
				idx.recordRun(run)
			}
			next := strings.TrimSpace(page.NextCursor)
			if next == "" {
				break
			}
			if _, repeated := seenCursors[next]; repeated {
				return OpenRunIndex{}, fmt.Errorf("%w: claim plane repeated ListRuns cursor for status %s",
					ErrOpenRunPageCapExceeded, status)
			}
			seenCursors[next] = struct{}{}
			cursor = next
		}
	}
	return idx, nil
}

// TotalRuns returns the number of non-terminal runs indexed.
func (idx OpenRunIndex) TotalRuns() int {
	return idx.totalRuns
}

// HasOpenRun reports whether runID is currently in any non-terminal status.
func (idx OpenRunIndex) HasOpenRun(runID string) bool {
	if len(idx.runs) == 0 {
		return false
	}
	_, ok := idx.runs[strings.TrimSpace(runID)]
	return ok
}

// HasOpenScope reports whether scopeID is covered by any non-terminal run for
// the given collector kind and instance ID.
func (idx OpenRunIndex) HasOpenScope(kind scope.CollectorKind, instanceID, scopeID string) bool {
	if len(idx.openScopes) == 0 {
		return false
	}
	key := openScopeKey{
		collectorKind: scope.CollectorKind(strings.TrimSpace(string(kind))),
		instanceID:    strings.TrimSpace(instanceID),
		scopeID:       strings.TrimSpace(scopeID),
	}
	_, ok := idx.openScopes[key]
	return ok
}

// HasCollectionOpenScope reports whether scopeID is covered by a run still in
// collection_pending or collection_active status for the given collector kind
// and instance ID.
func (idx OpenRunIndex) HasCollectionOpenScope(kind scope.CollectorKind, instanceID, scopeID string) bool {
	if len(idx.collectionOpenScopes) == 0 {
		return false
	}
	key := openScopeKey{
		collectorKind: scope.CollectorKind(strings.TrimSpace(string(kind))),
		instanceID:    strings.TrimSpace(instanceID),
		scopeID:       strings.TrimSpace(scopeID),
	}
	_, ok := idx.collectionOpenScopes[key]
	return ok
}

// recordRun indexes one non-terminal run and its extracted scope set.
func (idx *OpenRunIndex) recordRun(run workflow.Run) {
	if !isNonTerminalStatus(run.Status) {
		return
	}
	runID := strings.TrimSpace(run.RunID)
	if runID != "" {
		if idx.runs == nil {
			idx.runs = make(map[string]workflow.RunStatus)
		}
		if _, exists := idx.runs[runID]; !exists {
			idx.totalRuns++
		}
		idx.runs[runID] = run.Status
	}
	kind := scope.CollectorKind(strings.TrimSpace(run.RequestedCollector))
	instanceID, scopes := extractRunScopes(run.RequestedScopeSet)
	if kind == "" || instanceID == "" || len(scopes) == 0 {
		return
	}
	idx.recordScopes(kind, instanceID, scopes, isCollectionOpenStatus(run.Status))
}

// recordAdmitted indexes a run and its surviving work items after claim-plane
// admission succeeds so later plans in the same tick see them as open.
func (idx *OpenRunIndex) recordAdmitted(run workflow.Run, items []workflow.WorkItem) {
	if idx.runs == nil {
		idx.runs = make(map[string]workflow.RunStatus)
	}
	runID := strings.TrimSpace(run.RunID)
	if runID != "" {
		if _, exists := idx.runs[runID]; !exists {
			idx.totalRuns++
		}
		idx.runs[runID] = workflow.RunStatusCollectionPending
	}
	for _, item := range items {
		idx.recordScopes(
			item.CollectorKind,
			strings.TrimSpace(item.CollectorInstanceID),
			[]string{strings.TrimSpace(item.ScopeID)},
			true,
		)
	}
}

func (idx *OpenRunIndex) recordScopes(kind scope.CollectorKind, instanceID string, scopes []string, collectionOpen bool) {
	if idx.openScopes == nil {
		idx.openScopes = make(map[openScopeKey]struct{})
	}
	if collectionOpen && idx.collectionOpenScopes == nil {
		idx.collectionOpenScopes = make(map[openScopeKey]struct{})
	}
	for _, scopeID := range scopes {
		scopeID = strings.TrimSpace(scopeID)
		if scopeID == "" {
			continue
		}
		key := openScopeKey{
			collectorKind: kind,
			instanceID:    instanceID,
			scopeID:       scopeID,
		}
		idx.openScopes[key] = struct{}{}
		if collectionOpen {
			idx.collectionOpenScopes[key] = struct{}{}
		}
	}
}

func isNonTerminalStatus(status workflow.RunStatus) bool {
	switch status {
	case workflow.RunStatusCollectionPending,
		workflow.RunStatusCollectionActive,
		workflow.RunStatusCollectionComplete,
		workflow.RunStatusReducerConverging:
		return true
	default:
		return false
	}
}

func isCollectionOpenStatus(status workflow.RunStatus) bool {
	return status == workflow.RunStatusCollectionPending || status == workflow.RunStatusCollectionActive
}

// extractRunScopes parses the collector_instance_id and planned scope IDs from
// a run's requested_scope_set JSON document. It supports the standard planner
// shapes (targets[].scope_id, scope_ids[], and single scope_id) so future
// derived families work without modifying the engine.
func extractRunScopes(raw string) (string, []string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return "", nil
	}
	var doc struct {
		CollectorInstanceID string   `json:"collector_instance_id"`
		ScopeID             string   `json:"scope_id"`
		ScopeIDs            []string `json:"scope_ids"`
		Targets             []struct {
			ScopeID string `json:"scope_id"`
		} `json:"targets"`
	}
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return "", nil
	}
	instanceID := strings.TrimSpace(doc.CollectorInstanceID)
	if instanceID == "" {
		return "", nil
	}
	seen := make(map[string]struct{}, len(doc.Targets)+len(doc.ScopeIDs)+1)
	out := make([]string, 0, len(doc.Targets)+len(doc.ScopeIDs)+1)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	add(doc.ScopeID)
	for _, id := range doc.ScopeIDs {
		add(id)
	}
	for _, target := range doc.Targets {
		add(target.ScopeID)
	}
	return instanceID, out
}
