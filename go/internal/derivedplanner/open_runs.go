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
	// defaultOpenRunPageSize matches the workflow.v1 ListRuns server maximum
	// so open-run snapshots minimize round trips under high run volume.
	defaultOpenRunPageSize = 1000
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
// reported by the workflow.v1 claim plane. It indexes both core object
// requested_scope_set documents and eshu-workflow array requested_scope_set
// documents (["scope-a"], RequestedCollector = instanceID), and tracks the
// owning run IDs per scope so replay on a matching own RunID is never
// short-circuited.
type OpenRunIndex struct {
	runs                 map[string]workflow.RunStatus
	openScopes           map[openScopeKey]map[string]struct{}
	collectionOpenScopes map[openScopeKey]map[string]struct{}
	totalRuns            int
}

// NewOpenRunIndex builds an OpenRunIndex from an explicit slice of runs.
// Production ticks build it via loadOpenRunIndex; tests use this directly.
func NewOpenRunIndex(runs []workflow.Run) OpenRunIndex {
	idx := OpenRunIndex{
		runs:                 make(map[string]workflow.RunStatus, len(runs)),
		openScopes:           make(map[openScopeKey]map[string]struct{}),
		collectionOpenScopes: make(map[openScopeKey]map[string]struct{}),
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
		openScopes:           make(map[openScopeKey]map[string]struct{}),
		collectionOpenScopes: make(map[openScopeKey]map[string]struct{}),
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
	return idx.HasOpenScopeExcludingRun(kind, instanceID, scopeID, "")
}

// HasOpenScopeExcludingRun reports whether scopeID is covered by any
// non-terminal run other than excludeRunID for the given collector kind and
// instance ID. It checks both kind-qualified entries (core object scope sets)
// and kind-wildcard entries (eshu-workflow array scope sets where
// RequestedCollector carries the instance ID).
func (idx OpenRunIndex) HasOpenScopeExcludingRun(
	kind scope.CollectorKind,
	instanceID string,
	scopeID string,
	excludeRunID string,
) bool {
	return hasScopeInIndex(idx.openScopes, kind, instanceID, scopeID, excludeRunID)
}

// HasCollectionOpenScope reports whether scopeID is covered by a run still in
// collection_pending or collection_active status for the given collector kind
// and instance ID.
func (idx OpenRunIndex) HasCollectionOpenScope(kind scope.CollectorKind, instanceID, scopeID string) bool {
	return hasScopeInIndex(idx.collectionOpenScopes, kind, instanceID, scopeID, "")
}

// HasOpenScopeForRun reports whether scopeID is already covered by runID in
// this non-terminal open-run snapshot for the given collector kind and
// instance ID.
func (idx OpenRunIndex) HasOpenScopeForRun(
	kind scope.CollectorKind,
	instanceID string,
	scopeID string,
	runID string,
) bool {
	if len(idx.openScopes) == 0 {
		return false
	}
	trimmedKind := scope.CollectorKind(strings.TrimSpace(string(kind)))
	trimmedInstance := strings.TrimSpace(instanceID)
	trimmedScope := strings.TrimSpace(scopeID)
	trimmedRun := strings.TrimSpace(runID)
	if trimmedInstance == "" || trimmedScope == "" || trimmedRun == "" {
		return false
	}
	check := func(k scope.CollectorKind) bool {
		owners := idx.openScopes[openScopeKey{
			collectorKind: k,
			instanceID:    trimmedInstance,
			scopeID:       trimmedScope,
		}]
		_, ok := owners[trimmedRun]
		return ok
	}
	if trimmedKind != "" && check(trimmedKind) {
		return true
	}
	return check("")
}

// filterRequestedScopeSet narrows a workflow run's requested_scope_set JSON
// down to only survivingScopes after the open-run guard drops one or more
// items. Both wire formats are supported:
//   - eshu-workflow array format: ["scope-a", "scope-b"]
//   - core object format: {"collector_instance_id":"...", "targets":[{"scope_id":"..."}], ...}
//     (also supports scope_ids[] and scope_id).
//
// Any non-empty scope set that cannot be parsed or safely narrowed fails
// closed with an error so CreateRun never records dropped scopes as owned by
// the new run.
func filterRequestedScopeSet(raw string, survivingScopes map[string]struct{}) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	switch trimmed[0] {
	case '[':
		return filterRequestedScopeSetArray(trimmed, survivingScopes)
	case '{':
		return filterRequestedScopeSetObject(trimmed, survivingScopes)
	default:
		return "", fmt.Errorf("filter requested_scope_set: unsupported JSON format")
	}
}

func filterRequestedScopeSetArray(trimmed string, survivingScopes map[string]struct{}) (string, error) {
	var arr []string
	if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
		return "", fmt.Errorf("filter requested_scope_set array: %w", err)
	}
	kept := make([]string, 0, len(arr))
	for _, s := range arr {
		if _, ok := survivingScopes[strings.TrimSpace(s)]; ok {
			kept = append(kept, s)
		}
	}
	if len(kept) == 0 {
		return "", fmt.Errorf("filter requested_scope_set array: no surviving scopes remain")
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return "", fmt.Errorf("encode filtered requested_scope_set array: %w", err)
	}
	return string(encoded), nil
}

func filterRequestedScopeSetObject(trimmed string, survivingScopes map[string]struct{}) (string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return "", fmt.Errorf("filter requested_scope_set object: %w", err)
	}
	recognized := false
	keptAny := false
	if rawTargets, ok := obj["targets"]; ok {
		recognized = true
		var targets []json.RawMessage
		if err := json.Unmarshal(rawTargets, &targets); err != nil {
			return "", fmt.Errorf("filter requested_scope_set targets: %w", err)
		}
		keptTargets := make([]json.RawMessage, 0, len(targets))
		for _, rawTarget := range targets {
			var meta struct {
				ScopeID string `json:"scope_id"`
			}
			if err := json.Unmarshal(rawTarget, &meta); err != nil {
				return "", fmt.Errorf("filter requested_scope_set target: %w", err)
			}
			if _, keep := survivingScopes[strings.TrimSpace(meta.ScopeID)]; keep {
				keptTargets = append(keptTargets, rawTarget)
			}
		}
		if len(keptTargets) > 0 {
			keptAny = true
		}
		encodedTargets, err := json.Marshal(keptTargets)
		if err != nil {
			return "", fmt.Errorf("encode filtered requested_scope_set targets: %w", err)
		}
		obj["targets"] = encodedTargets
	}
	if rawScopeIDs, ok := obj["scope_ids"]; ok {
		recognized = true
		var scopeIDs []string
		if err := json.Unmarshal(rawScopeIDs, &scopeIDs); err != nil {
			return "", fmt.Errorf("filter requested_scope_set scope_ids: %w", err)
		}
		keptIDs := make([]string, 0, len(scopeIDs))
		for _, s := range scopeIDs {
			if _, keep := survivingScopes[strings.TrimSpace(s)]; keep {
				keptIDs = append(keptIDs, s)
			}
		}
		if len(keptIDs) > 0 {
			keptAny = true
		}
		encodedIDs, err := json.Marshal(keptIDs)
		if err != nil {
			return "", fmt.Errorf("encode filtered requested_scope_set scope_ids: %w", err)
		}
		obj["scope_ids"] = encodedIDs
	}
	if rawScopeID, ok := obj["scope_id"]; ok {
		recognized = true
		var scopeID string
		if err := json.Unmarshal(rawScopeID, &scopeID); err != nil {
			return "", fmt.Errorf("filter requested_scope_set scope_id: %w", err)
		}
		if _, keep := survivingScopes[strings.TrimSpace(scopeID)]; keep {
			keptAny = true
		} else {
			delete(obj, "scope_id")
		}
	}
	if !recognized {
		return "", fmt.Errorf("filter requested_scope_set object: no recognized scope field")
	}
	if !keptAny {
		return "", fmt.Errorf("filter requested_scope_set object: no surviving scopes remain")
	}
	encoded, err := json.Marshal(obj)
	if err != nil {
		return "", fmt.Errorf("encode filtered requested_scope_set object: %w", err)
	}
	return string(encoded), nil
}

func hasScopeInIndex(
	index map[openScopeKey]map[string]struct{},
	kind scope.CollectorKind,
	instanceID string,
	scopeID string,
	excludeRunID string,
) bool {
	if len(index) == 0 {
		return false
	}
	trimmedKind := scope.CollectorKind(strings.TrimSpace(string(kind)))
	trimmedInstance := strings.TrimSpace(instanceID)
	trimmedScope := strings.TrimSpace(scopeID)
	trimmedExclude := strings.TrimSpace(excludeRunID)
	if trimmedInstance == "" || trimmedScope == "" {
		return false
	}
	check := func(k scope.CollectorKind) bool {
		owners := index[openScopeKey{
			collectorKind: k,
			instanceID:    trimmedInstance,
			scopeID:       trimmedScope,
		}]
		for ownerRunID := range owners {
			if trimmedExclude != "" && ownerRunID == trimmedExclude {
				continue
			}
			return true
		}
		return false
	}
	if trimmedKind != "" && check(trimmedKind) {
		return true
	}
	// eshu-workflow array scope-sets carry RequestedCollector = instanceID
	// without a collector kind; those entries are stored under kind == "".
	return check("")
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
	kind, instanceID, scopes := extractRunScopes(run.RequestedCollector, run.RequestedScopeSet)
	if instanceID == "" || len(scopes) == 0 {
		return
	}
	idx.recordScopes(kind, instanceID, runID, scopes, isCollectionOpenStatus(run.Status))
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
			runID,
			[]string{strings.TrimSpace(item.ScopeID)},
			true,
		)
	}
}

func (idx *OpenRunIndex) recordScopes(
	kind scope.CollectorKind,
	instanceID string,
	runID string,
	scopes []string,
	collectionOpen bool,
) {
	if idx.openScopes == nil {
		idx.openScopes = make(map[openScopeKey]map[string]struct{})
	}
	if collectionOpen && idx.collectionOpenScopes == nil {
		idx.collectionOpenScopes = make(map[openScopeKey]map[string]struct{})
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
		if idx.openScopes[key] == nil {
			idx.openScopes[key] = make(map[string]struct{}, 1)
		}
		idx.openScopes[key][runID] = struct{}{}
		if collectionOpen {
			if idx.collectionOpenScopes[key] == nil {
				idx.collectionOpenScopes[key] = make(map[string]struct{}, 1)
			}
			idx.collectionOpenScopes[key][runID] = struct{}{}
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

// extractRunScopes parses collector kind, collector_instance_id, and planned
// scope IDs from both supported requested_scope_set wire formats:
//
//  1. eshu-workflow TargetPlanner array format:
//     RequestedScopeSet = ["scope-a", "scope-b"], RequestedCollector = instanceID
//     (returned with collectorKind == "" so lookups match by (instanceID, scopeID)).
//  2. Core planner object format:
//     RequestedScopeSet = {"collector_instance_id":"...", "targets":[{"scope_id":"..."}]}
//     (also supports scope_ids[] and single scope_id), RequestedCollector = collectorKind.
func extractRunScopes(requestedCollector, raw string) (scope.CollectorKind, string, []string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	switch trimmed[0] {
	case '[':
		var arr []string
		if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
			return "", "", nil
		}
		instanceID := strings.TrimSpace(requestedCollector)
		if instanceID == "" {
			return "", "", nil
		}
		return "", instanceID, dedupeNonBlankStrings(arr)
	case '{':
		var doc struct {
			CollectorInstanceID string   `json:"collector_instance_id"`
			ScopeID             string   `json:"scope_id"`
			ScopeIDs            []string `json:"scope_ids"`
			Targets             []struct {
				ScopeID string `json:"scope_id"`
			} `json:"targets"`
		}
		if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
			return "", "", nil
		}
		instanceID := strings.TrimSpace(doc.CollectorInstanceID)
		kind := scope.CollectorKind(strings.TrimSpace(requestedCollector))
		if instanceID == "" {
			instanceID = strings.TrimSpace(requestedCollector)
			kind = ""
		}
		if instanceID == "" {
			return "", "", nil
		}
		rawScopes := make([]string, 0, len(doc.Targets)+len(doc.ScopeIDs)+1)
		rawScopes = append(rawScopes, doc.ScopeID)
		rawScopes = append(rawScopes, doc.ScopeIDs...)
		for _, target := range doc.Targets {
			rawScopes = append(rawScopes, target.ScopeID)
		}
		return kind, instanceID, dedupeNonBlankStrings(rawScopes)
	default:
		return "", "", nil
	}
}

func dedupeNonBlankStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, dup := seen[value]; dup {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
