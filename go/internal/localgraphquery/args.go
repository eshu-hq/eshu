// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

var errInvalidArg = errors.New("invalid argument")

func rejectUnknownArgs(args map[string]any, allowed map[string]struct{}) error {
	if len(args) == 0 {
		return nil
	}
	var unknown []string
	for k := range args {
		if _, ok := allowed[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return fmt.Errorf("%w: unsupported parameter(s): %s", errInvalidArg, strings.Join(unknown, ", "))
}

func argString(args map[string]any, key string) (string, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", true, fmt.Errorf("%w: %s must be a string", errInvalidArg, key)
	}
	return s, true, nil
}

func argBool(args map[string]any, key string) (bool, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return false, false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, true, fmt.Errorf("%w: %s must be a boolean", errInvalidArg, key)
	}
	return b, true, nil
}

func argInt(args map[string]any, key string) (int, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return 0, false, nil
	}
	switch v := raw.(type) {
	case int:
		return v, true, nil
	case int32:
		return int(v), true, nil
	case int64:
		return int(v), true, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < math.MinInt32 || v > math.MaxInt32 {
			return 0, true, fmt.Errorf("%w: %s must be an integer", errInvalidArg, key)
		}
		return int(v), true, nil
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, true, fmt.Errorf("%w: %s must be an integer", errInvalidArg, key)
		}
		return int(n), true, nil
	default:
		return 0, true, fmt.Errorf("%w: %s must be an integer", errInvalidArg, key)
	}
}

func argBoundedInt(args map[string]any, key string, minVal, maxVal int) (int, error) {
	v, present, err := argInt(args, key)
	if err != nil {
		return 0, err
	}
	if !present {
		return 0, nil
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("%w: %s must be between %d and %d", errInvalidArg, key, minVal, maxVal)
	}
	return v, nil
}

func argStringSlice(args map[string]any, key string) ([]string, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil, nil
	}
	switch v := raw.(type) {
	case []string:
		out := make([]string, len(v))
		copy(out, v)
		return out, nil
	case []any:
		out := make([]string, 0, len(v))
		for i, elem := range v {
			s, ok := elem.(string)
			if !ok {
				return nil, fmt.Errorf("%w: %s[%d] must be a string", errInvalidArg, key, i)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: %s must be an array of strings", errInvalidArg, key)
	}
}

func decodeFindSymbolArgs(args map[string]any) (FindSymbolRequest, error) {
	allowed := map[string]struct{}{
		"symbol": {}, "match_mode": {}, "entity_type": {}, "entity_types": {},
		"language": {}, "limit": {}, "offset": {}, "fields": {}, "repo_id": {},
	}
	if err := rejectUnknownArgs(args, allowed); err != nil {
		return FindSymbolRequest{}, err
	}
	var req FindSymbolRequest
	var err error
	if req.Symbol, _, err = argString(args, "symbol"); err != nil {
		return FindSymbolRequest{}, err
	}
	if req.MatchMode, _, err = argString(args, "match_mode"); err != nil {
		return FindSymbolRequest{}, err
	}
	if req.EntityType, _, err = argString(args, "entity_type"); err != nil {
		return FindSymbolRequest{}, err
	}
	if req.EntityTypes, err = argStringSlice(args, "entity_types"); err != nil {
		return FindSymbolRequest{}, err
	}
	if req.Language, _, err = argString(args, "language"); err != nil {
		return FindSymbolRequest{}, err
	}
	if req.Limit, err = argBoundedInt(args, "limit", 1, MaxFindSymbolLimit); err != nil {
		return FindSymbolRequest{}, err
	}
	if req.Offset, err = argBoundedInt(args, "offset", 0, MaxStandardOffset); err != nil {
		return FindSymbolRequest{}, err
	}
	if req.Fields, err = argStringSlice(args, "fields"); err != nil {
		return FindSymbolRequest{}, err
	}
	if req.RepoID, _, err = argString(args, "repo_id"); err != nil {
		return FindSymbolRequest{}, err
	}
	return req, nil
}

func decodeTraversalArgs(args map[string]any) (TraversalRequest, error) {
	allowed := map[string]struct{}{
		"symbol": {}, "entity_id": {}, "uid": {}, "max_depth": {},
		"limit": {}, "offset": {}, "fields": {}, "repo_id": {},
	}
	if err := rejectUnknownArgs(args, allowed); err != nil {
		return TraversalRequest{}, err
	}
	var req TraversalRequest
	var err error
	if req.Symbol, _, err = argString(args, "symbol"); err != nil {
		return TraversalRequest{}, err
	}
	if req.EntityID, _, err = argString(args, "entity_id"); err != nil {
		return TraversalRequest{}, err
	}
	if req.UID, _, err = argString(args, "uid"); err != nil {
		return TraversalRequest{}, err
	}
	if req.MaxDepth, err = argBoundedInt(args, "max_depth", 1, MaxTraversalDepth); err != nil {
		return TraversalRequest{}, err
	}
	if req.Limit, err = argBoundedInt(args, "limit", 1, MaxTraversalLimit); err != nil {
		return TraversalRequest{}, err
	}
	if req.Offset, err = argBoundedInt(args, "offset", 0, MaxStandardOffset); err != nil {
		return TraversalRequest{}, err
	}
	if req.Fields, err = argStringSlice(args, "fields"); err != nil {
		return TraversalRequest{}, err
	}
	if req.RepoID, _, err = argString(args, "repo_id"); err != nil {
		return TraversalRequest{}, err
	}
	return req, nil
}

func decodeCallChainArgs(args map[string]any) (FindFunctionCallChainRequest, error) {
	allowed := map[string]struct{}{
		"start": {}, "start_entity_id": {}, "end": {}, "end_entity_id": {},
		"max_depth": {}, "limit": {}, "offset": {}, "fields": {}, "repo_id": {},
		"cross_repo": {}, "start_repo_id": {}, "end_repo_id": {},
	}
	if err := rejectUnknownArgs(args, allowed); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	var req FindFunctionCallChainRequest
	var err error
	if req.Start, _, err = argString(args, "start"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.StartEntityID, _, err = argString(args, "start_entity_id"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.End, _, err = argString(args, "end"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.EndEntityID, _, err = argString(args, "end_entity_id"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.MaxDepth, err = argBoundedInt(args, "max_depth", 1, MaxCallChainDepth); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.Limit, err = argBoundedInt(args, "limit", 1, MaxCallChainLimit); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.Offset, err = argBoundedInt(args, "offset", 0, MaxCallChainOffset); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.Fields, err = argStringSlice(args, "fields"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.RepoID, _, err = argString(args, "repo_id"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.CrossRepo, _, err = argBool(args, "cross_repo"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.StartRepoID, _, err = argString(args, "start_repo_id"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	if req.EndRepoID, _, err = argString(args, "end_repo_id"); err != nil {
		return FindFunctionCallChainRequest{}, err
	}
	return req, nil
}

func decodeDeadCodeArgs(args map[string]any) (FindDeadCodeRequest, error) {
	allowed := map[string]struct{}{
		"exclude_decorated_with": {}, "limit": {}, "offset": {}, "fields": {}, "repo_id": {},
	}
	if err := rejectUnknownArgs(args, allowed); err != nil {
		return FindDeadCodeRequest{}, err
	}
	var req FindDeadCodeRequest
	var err error
	if req.ExcludeDecoratedWith, err = argStringSlice(args, "exclude_decorated_with"); err != nil {
		return FindDeadCodeRequest{}, err
	}
	if req.Limit, err = argBoundedInt(args, "limit", 1, MaxDeadCodeLimit); err != nil {
		return FindDeadCodeRequest{}, err
	}
	if req.Offset, err = argBoundedInt(args, "offset", 0, MaxDeadCodeOffset); err != nil {
		return FindDeadCodeRequest{}, err
	}
	if req.Fields, err = argStringSlice(args, "fields"); err != nil {
		return FindDeadCodeRequest{}, err
	}
	if req.RepoID, _, err = argString(args, "repo_id"); err != nil {
		return FindDeadCodeRequest{}, err
	}
	return req, nil
}

func decodeIndexStatusArgs(args map[string]any) (GetIndexStatusRequest, error) {
	allowed := map[string]struct{}{"fields": {}}
	if err := rejectUnknownArgs(args, allowed); err != nil {
		return GetIndexStatusRequest{}, err
	}
	fields, err := argStringSlice(args, "fields")
	if err != nil {
		return GetIndexStatusRequest{}, err
	}
	return GetIndexStatusRequest{Fields: fields}, nil
}

func decodeDetectChangesArgs(args map[string]any) (DetectChangesRequest, error) {
	allowed := map[string]struct{}{
		"base_ref": {}, "staged": {}, "include_untracked": {}, "max_depth": {},
		"max_callers_per_symbol": {}, "limit": {}, "offset": {}, "fields": {}, "repo_id": {},
	}
	if err := rejectUnknownArgs(args, allowed); err != nil {
		return DetectChangesRequest{}, err
	}
	var req DetectChangesRequest
	var err error
	if req.BaseRef, _, err = argString(args, "base_ref"); err != nil {
		return DetectChangesRequest{}, err
	}
	if req.Staged, _, err = argBool(args, "staged"); err != nil {
		return DetectChangesRequest{}, err
	}
	if req.IncludeUntracked, _, err = argBool(args, "include_untracked"); err != nil {
		return DetectChangesRequest{}, err
	}
	if req.MaxDepth, err = argBoundedInt(args, "max_depth", 1, MaxDetectChangesDepth); err != nil {
		return DetectChangesRequest{}, err
	}
	if req.MaxCallersPerSymbol, err = argBoundedInt(args, "max_callers_per_symbol", 1, MaxDetectChangesCallers); err != nil {
		return DetectChangesRequest{}, err
	}
	if req.Limit, err = argBoundedInt(args, "limit", 1, MaxDetectChangesLimit); err != nil {
		return DetectChangesRequest{}, err
	}
	if req.Offset, err = argBoundedInt(args, "offset", 0, MaxStandardOffset); err != nil {
		return DetectChangesRequest{}, err
	}
	if req.Fields, err = argStringSlice(args, "fields"); err != nil {
		return DetectChangesRequest{}, err
	}
	if req.RepoID, _, err = argString(args, "repo_id"); err != nil {
		return DetectChangesRequest{}, err
	}
	return req, nil
}

func decodeRepoMapArgs(args map[string]any) (RepoMapRequest, error) {
	allowed := map[string]struct{}{
		"max_hubs": {}, "max_clusters": {}, "max_bytes": {}, "fields": {}, "repo_id": {},
	}
	if err := rejectUnknownArgs(args, allowed); err != nil {
		return RepoMapRequest{}, err
	}
	var req RepoMapRequest
	var err error
	if req.MaxHubs, err = argBoundedInt(args, "max_hubs", 1, MaxRepoMapHubs); err != nil {
		return RepoMapRequest{}, err
	}
	if req.MaxClusters, err = argBoundedInt(args, "max_clusters", 1, MaxRepoMapClusters); err != nil {
		return RepoMapRequest{}, err
	}
	if req.MaxBytes, err = argBoundedInt(args, "max_bytes", MinRepoMapMaxBytes, DefaultRepoMapMaxBytes); err != nil {
		return RepoMapRequest{}, err
	}
	if req.Fields, err = argStringSlice(args, "fields"); err != nil {
		return RepoMapRequest{}, err
	}
	if req.RepoID, _, err = argString(args, "repo_id"); err != nil {
		return RepoMapRequest{}, err
	}
	return req, nil
}
