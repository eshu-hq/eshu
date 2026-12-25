// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"encoding/json"
	"fmt"
	"strings"
)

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
	if rawCandidates, ok := obj["candidates"]; ok {
		recognized = true
		var candidates []json.RawMessage
		if err := json.Unmarshal(rawCandidates, &candidates); err != nil {
			return "", fmt.Errorf("filter requested_scope_set candidates: %w", err)
		}
		keptCandidates := make([]json.RawMessage, 0, len(candidates))
		for _, rawCandidate := range candidates {
			var meta struct {
				ScopeID string `json:"scope_id"`
			}
			if err := json.Unmarshal(rawCandidate, &meta); err != nil {
				return "", fmt.Errorf("filter requested_scope_set candidate: %w", err)
			}
			if _, keep := survivingScopes[strings.TrimSpace(meta.ScopeID)]; keep {
				keptCandidates = append(keptCandidates, rawCandidate)
			}
		}
		if len(keptCandidates) > 0 {
			keptAny = true
		}
		encodedCandidates, err := json.Marshal(keptCandidates)
		if err != nil {
			return "", fmt.Errorf("encode filtered requested_scope_set candidates: %w", err)
		}
		obj["candidates"] = encodedCandidates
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
