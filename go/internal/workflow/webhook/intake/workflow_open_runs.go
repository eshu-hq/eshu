// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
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

var knownCollectorKinds = func() map[scope.CollectorKind]struct{} {
	all := scope.AllCollectorKinds()
	out := make(map[scope.CollectorKind]struct{}, len(all))
	for _, kind := range all {
		out[kind] = struct{}{}
	}
	return out
}()

// openRunIndex indexes non-terminal runs by exact RunID and by
// (collectorKind, instanceID, scopeID) mapped to the set of non-terminal
// RunIDs covering that tuple.
type openRunIndex struct {
	runIDs           map[string]struct{}
	scopes           map[openScopeKey]map[string]struct{}
	unrecognizedRuns int
}

type openScopeKey struct {
	collectorKind scope.CollectorKind
	instanceID    string
	scopeID       string
}

func newOpenRunIndex() *openRunIndex {
	return &openRunIndex{
		runIDs: make(map[string]struct{}),
		scopes: make(map[openScopeKey]map[string]struct{}),
	}
}

func (idx *openRunIndex) hasRun(runID string) bool {
	if idx == nil {
		return false
	}
	_, ok := idx.runIDs[strings.TrimSpace(runID)]
	return ok
}

// hasOtherRunCoveringScope reports whether any non-terminal run other than
// excludeRunID already covers (kind, instanceID, scopeID). Excluding the plan's
// own RunID ensures partial-admission failures (CreateRun committed,
// EnqueueWorkItems failed) recover on redelivery instead of dropping work.
func (idx *openRunIndex) hasOtherRunCoveringScope(
	kind scope.CollectorKind,
	instanceID, scopeID, excludeRunID string,
) bool {
	if idx == nil {
		return false
	}
	runIDs := idx.scopes[openScopeKey{
		collectorKind: kind,
		instanceID:    strings.TrimSpace(instanceID),
		scopeID:       strings.TrimSpace(scopeID),
	}]
	exclude := strings.TrimSpace(excludeRunID)
	for runID := range runIDs {
		if runID != exclude {
			return true
		}
	}
	return false
}

func (idx *openRunIndex) addScope(kind scope.CollectorKind, instanceID, scopeID, runID string) {
	if idx == nil {
		return
	}
	instanceID = strings.TrimSpace(instanceID)
	scopeID = strings.TrimSpace(scopeID)
	if kind == "" || instanceID == "" || scopeID == "" {
		return
	}
	key := openScopeKey{
		collectorKind: kind,
		instanceID:    instanceID,
		scopeID:       scopeID,
	}
	owners := idx.scopes[key]
	if owners == nil {
		owners = make(map[string]struct{}, 1)
		idx.scopes[key] = owners
	}
	owners[strings.TrimSpace(runID)] = struct{}{}
}

func indexInstanceKinds(instances []workflow.CollectorInstance) map[string]scope.CollectorKind {
	kinds := make(map[string]scope.CollectorKind, len(instances))
	for _, inst := range instances {
		id := strings.TrimSpace(inst.InstanceID)
		if id != "" && inst.CollectorKind != "" {
			kinds[id] = inst.CollectorKind
		}
	}
	return kinds
}

type requestedScopeSetDoc struct {
	CollectorKind       string   `json:"collector_kind"`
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

func (s *WorkflowSubmitter) loadOpenRuns(
	ctx context.Context,
	instanceKinds map[string]scope.CollectorKind,
) (*openRunIndex, error) {
	loadCtx := ctx
	if s.cfg.OpenRunLoadTimeout > 0 {
		var cancel context.CancelFunc
		loadCtx, cancel = context.WithTimeout(ctx, s.cfg.OpenRunLoadTimeout)
		defer cancel()
	}
	idx := newOpenRunIndex()
	for _, status := range nonTerminalRunStatuses {
		cursor := ""
		seenCursors := make(map[string]struct{})
		for pageNum := 0; ; pageNum++ {
			if err := loadCtx.Err(); err != nil {
				return nil, fmt.Errorf("%w: open-run load deadline exceeded (%s): %w", ErrClaimPlaneUnavailable, status, err)
			}
			if pageNum >= s.cfg.MaxOpenRunPages {
				return nil, fmt.Errorf(
					"%w: open-run pagination cap (%d pages) exceeded for status %q",
					ErrClaimPlaneUnavailable, s.cfg.MaxOpenRunPages, status,
				)
			}
			page, err := s.client.ListRuns(loadCtx, status, s.cfg.OpenRunPageLimit, cursor)
			if err != nil {
				return nil, fmt.Errorf("%w: list runs (%s): %w", ErrClaimPlaneUnavailable, status, err)
			}
			for _, run := range page.Runs {
				indexOpenRun(loadCtx, idx, run, instanceKinds, s.cfg.Logger)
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

func indexOpenRun(
	ctx context.Context,
	idx *openRunIndex,
	run workflow.Run,
	instanceKinds map[string]scope.CollectorKind,
	logger *slog.Logger,
) {
	runID := strings.TrimSpace(run.RunID)
	if runID != "" {
		idx.runIDs[runID] = struct{}{}
	}
	raw := strings.TrimSpace(run.RequestedScopeSet)
	if raw == "" {
		return
	}
	switch raw[0] {
	case '[':
		indexOpenRunArray(ctx, idx, run, runID, raw, instanceKinds, logger)
	case '{':
		indexOpenRunObject(ctx, idx, run, runID, raw, instanceKinds, logger)
	default:
		recordUnrecognizedScopeSet(ctx, idx, run, runID, logger, "unrecognized_scope_set_shape")
	}
}

func indexOpenRunArray(
	ctx context.Context,
	idx *openRunIndex,
	run workflow.Run,
	runID, raw string,
	instanceKinds map[string]scope.CollectorKind,
	logger *slog.Logger,
) {
	var scopes []string
	if err := json.Unmarshal([]byte(raw), &scopes); err != nil {
		recordUnrecognizedScopeSet(ctx, idx, run, runID, logger, "invalid_scope_set_array")
		return
	}
	if len(scopes) == 0 {
		return
	}
	collectorKind, instanceID := resolveArrayCollectorIdentity(run, runID, instanceKinds)
	if collectorKind == "" || instanceID == "" {
		recordUnrecognizedScopeSet(ctx, idx, run, runID, logger, "unresolved_collector_identity")
		return
	}
	added := false
	for _, scopeID := range scopes {
		if strings.TrimSpace(scopeID) == "" {
			continue
		}
		idx.addScope(collectorKind, instanceID, scopeID, runID)
		added = true
	}
	if !added {
		recordUnrecognizedScopeSet(ctx, idx, run, runID, logger, "empty_scope_set_entries")
	}
}

func indexOpenRunObject(
	ctx context.Context,
	idx *openRunIndex,
	run workflow.Run,
	runID, raw string,
	instanceKinds map[string]scope.CollectorKind,
	logger *slog.Logger,
) {
	var doc requestedScopeSetDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		recordUnrecognizedScopeSet(ctx, idx, run, runID, logger, "invalid_scope_set_object")
		return
	}
	scopes := extractObjectScopeIDs(doc)
	if len(scopes) == 0 {
		if isEmptyJSONObject(raw) {
			return
		}
		recordUnrecognizedScopeSet(ctx, idx, run, runID, logger, "unrecognized_scope_set_object")
		return
	}
	collectorKind, instanceID := resolveObjectCollectorIdentity(run, runID, doc, instanceKinds)
	if collectorKind == "" || instanceID == "" {
		recordUnrecognizedScopeSet(ctx, idx, run, runID, logger, "unresolved_collector_identity")
		return
	}
	for _, scopeID := range scopes {
		idx.addScope(collectorKind, instanceID, scopeID, runID)
	}
}

func extractObjectScopeIDs(doc requestedScopeSetDoc) []string {
	var scopes []string
	appendNonBlank := func(value string) {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			scopes = append(scopes, trimmed)
		}
	}
	appendNonBlank(doc.ScopeID)
	for _, scopeID := range doc.ScopeIDs {
		appendNonBlank(scopeID)
	}
	for _, target := range doc.Targets {
		appendNonBlank(target.ScopeID)
	}
	if doc.Host != nil {
		appendNonBlank(doc.Host.Scope.ID)
	}
	return scopes
}

func isEmptyJSONObject(raw string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return false
	}
	return len(fields) == 0
}

func resolveArrayCollectorIdentity(
	run workflow.Run,
	runID string,
	instanceKinds map[string]scope.CollectorKind,
) (scope.CollectorKind, string) {
	reqCollector := strings.TrimSpace(run.RequestedCollector)
	if kind, ok := instanceKinds[reqCollector]; ok {
		return kind, reqCollector
	}
	if kind, instanceID, ok := parseScheduledRunIdentity(runID, reqCollector); ok {
		return kind, instanceID
	}
	if kind := scope.CollectorKind(reqCollector); isKnownCollectorKind(kind) {
		if instanceID := instanceIDFromRunID(kind, runID); instanceID != "" {
			return kind, instanceID
		}
	}
	return "", ""
}

func resolveObjectCollectorIdentity(
	run workflow.Run,
	runID string,
	doc requestedScopeSetDoc,
	instanceKinds map[string]scope.CollectorKind,
) (scope.CollectorKind, string) {
	reqCollector := strings.TrimSpace(run.RequestedCollector)
	instanceID := strings.TrimSpace(doc.CollectorInstanceID)
	var collectorKind scope.CollectorKind
	if kind, ok := instanceKinds[reqCollector]; ok {
		collectorKind = kind
		if instanceID == "" {
			instanceID = reqCollector
		}
	} else if reqCollector != "" {
		collectorKind = scope.CollectorKind(reqCollector)
	}
	if collectorKind == "" && strings.TrimSpace(doc.CollectorKind) != "" {
		collectorKind = scope.CollectorKind(strings.TrimSpace(doc.CollectorKind))
	}
	if collectorKind == "" && instanceID != "" {
		if kind, ok := instanceKinds[instanceID]; ok {
			collectorKind = kind
		}
	}
	if instanceID == "" && collectorKind != "" {
		instanceID = instanceIDFromRunID(collectorKind, runID)
	}
	return collectorKind, instanceID
}

// parseScheduledRunIdentity parses eshu-workflow coordinator run IDs of the
// form "sched-<family>-<instance>-<unix>".
func parseScheduledRunIdentity(runID, reqCollector string) (scope.CollectorKind, string, bool) {
	const prefix = "sched-"
	if !strings.HasPrefix(runID, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(runID, prefix)
	family, afterFamily, ok := strings.Cut(rest, "-")
	if !ok {
		return "", "", false
	}
	kind := scope.CollectorKind(family)
	if !isKnownCollectorKind(kind) {
		return "", "", false
	}
	if reqCollector != "" && reqCollector != family {
		return kind, reqCollector, true
	}
	lastDash := strings.LastIndex(afterFamily, "-")
	if lastDash <= 0 || !isAllDigits(afterFamily[lastDash+1:]) {
		return "", "", false
	}
	instanceID := strings.TrimSpace(afterFamily[:lastDash])
	if instanceID == "" {
		return "", "", false
	}
	return kind, instanceID, true
}

func isKnownCollectorKind(kind scope.CollectorKind) bool {
	_, ok := knownCollectorKinds[kind]
	return ok
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func recordUnrecognizedScopeSet(
	ctx context.Context,
	idx *openRunIndex,
	run workflow.Run,
	runID string,
	logger *slog.Logger,
	reason string,
) {
	if idx != nil {
		idx.unrecognizedRuns++
	}
	if logger == nil {
		return
	}
	logger.WarnContext(ctx, "webhook open-run guard encountered unrecognized requested_scope_set",
		slog.String("run_id", runID),
		slog.String("status", string(run.Status)),
		slog.String("trigger_kind", string(run.TriggerKind)),
		slog.String("reason", reason),
	)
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
