// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// GetRepoMap returns a compact, byte-budgeted (<= 6,000 bytes) architectural map
// combining highest fan-in hubs and module clusters.
func (s *Service) GetRepoMap(
	ctx context.Context,
	req RepoMapRequest,
) (apicontract.ResponseEnvelope, error) {
	return s.observe(ToolGetRepoMap, func() (apicontract.ResponseEnvelope, bool, error) {
		return s.getRepoMap(ctx, req)
	})
}

func (s *Service) getRepoMap(
	ctx context.Context,
	req RepoMapRequest,
) (apicontract.ResponseEnvelope, bool, error) {
	if s.reader == nil {
		return errorEnvelope(ToolGetRepoMap, apicontract.ErrorCodeBackendUnavailable, "localgraph reader is not configured", nil), false, nil
	}
	normalized, parsedFields, errEnv := s.validateRepoMapRequest(ctx, req)
	if errEnv != nil {
		return *errEnv, false, nil
	}

	freshness, status, envErr, err := s.readFreshnessAndStatus(ctx, ToolGetRepoMap)
	if err != nil {
		return envErr, false, err
	}

	rawHubs, err := s.reader.TopHubs(ctx, normalized.MaxHubs)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolGetRepoMap, "top_hubs", err)
		return env, false, wrapped
	}
	rawClusters, err := s.reader.ModuleClusters(ctx, normalized.MaxClusters)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolGetRepoMap, "module_clusters", err)
		return env, false, wrapped
	}

	hubs, evidence := toRankedRepoMapHubs(rawHubs)
	clusters := sortModuleClusters(rawClusters)
	// Worktree-wide counts, languages, and clusters reflect every indexed extractor,
	// even when the top MaxHubs happen to come from a single language (e.g. go_ast).
	evidence.addAll(status.Extractors)
	basis := evidence.basis(nil)

	reason := fmt.Sprintf(
		"ranked and summarized repo map derived from %s%s",
		describeCallGraphBasis(basis, evidence),
		freshnessReasonSuffix(freshness),
	)
	// get_repo_map is always derived (ranked/summarized projection, C3.4).
	truth := newTruthEnvelope(ToolGetRepoMap, apicontract.TruthLevelDerived, basis, freshness, reason)

	baseData := RepoMapData{
		Store:               StoreKindSQLite,
		WorktreeRoot:        status.WorktreeRoot,
		FileCount:           status.FileCount,
		NodeCount:           status.NodeCount,
		EdgeCount:           status.EdgeCount,
		Languages:           append([]string(nil), status.Languages...),
		Hubs:                hubs,
		Clusters:            clusters,
		TokenEstimateMethod: TokenEstimateMethod,
	}

	env, budgetCut, err := fitRepoMapBudget(baseData, truth, parsedFields, normalized.MaxBytes)
	if err != nil {
		errEnv, wrapped := storeErrorEnvelope(ToolGetRepoMap, "budget_fit", err)
		return errEnv, budgetCut, wrapped
	}
	return env, budgetCut, nil
}

func (s *Service) validateRepoMapRequest(
	ctx context.Context,
	req RepoMapRequest,
) (RepoMapRequest, [][]string, *apicontract.ResponseEnvelope) {
	if req.MaxHubs == 0 {
		req.MaxHubs = DefaultRepoMapMaxHubs
	}
	if req.MaxHubs < 1 || req.MaxHubs > MaxRepoMapHubs {
		env := errorEnvelope(
			ToolGetRepoMap,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("max_hubs must be between 1 and %d", MaxRepoMapHubs),
			nil,
		)
		return req, nil, &env
	}
	if req.MaxClusters == 0 {
		req.MaxClusters = DefaultRepoMapMaxClusters
	}
	if req.MaxClusters < 1 || req.MaxClusters > MaxRepoMapClusters {
		env := errorEnvelope(
			ToolGetRepoMap,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("max_clusters must be between 1 and %d", MaxRepoMapClusters),
			nil,
		)
		return req, nil, &env
	}
	if req.MaxBytes == 0 {
		req.MaxBytes = DefaultRepoMapMaxBytes
	}
	if req.MaxBytes < MinRepoMapMaxBytes || req.MaxBytes > DefaultRepoMapMaxBytes {
		env := errorEnvelope(
			ToolGetRepoMap,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("max_bytes must be between %d and %d", MinRepoMapMaxBytes, DefaultRepoMapMaxBytes),
			nil,
		)
		return req, nil, &env
	}
	parsedFields, err := validateAndParseFields(req.Fields)
	if err != nil {
		env := errorEnvelope(ToolGetRepoMap, apicontract.ErrorCodeInvalidArgument, err.Error(), nil)
		return req, nil, &env
	}
	if envErr := s.validateRepoID(ctx, ToolGetRepoMap, req.RepoID); envErr != nil {
		return req, nil, envErr
	}
	return req, parsedFields, nil
}

func toRankedRepoMapHubs(records []localgraph.HubRecord) ([]RepoMapHub, extractorEvidence) {
	hubs := make([]RepoMapHub, 0, len(records))
	var evidence extractorEvidence
	for _, r := range records {
		evidence.add(r.Symbol.Extractor)
		hubs = append(hubs, RepoMapHub{
			UID:       r.Symbol.UID,
			Name:      r.Symbol.Name,
			Qualified: r.Symbol.Qualified,
			Kind:      r.Symbol.Kind,
			Path:      r.Symbol.Path,
			StartLine: r.Symbol.StartLine,
			InDegree:  r.InDegree,
			OutDegree: r.OutCount,
			Language:  r.Symbol.Language,
			Extractor: r.Symbol.Extractor,
		})
	}
	sort.Slice(hubs, func(i, j int) bool {
		if hubs[i].InDegree != hubs[j].InDegree {
			return hubs[i].InDegree > hubs[j].InDegree
		}
		if hubs[i].OutDegree != hubs[j].OutDegree {
			return hubs[i].OutDegree > hubs[j].OutDegree
		}
		if hubs[i].Path != hubs[j].Path {
			return hubs[i].Path < hubs[j].Path
		}
		if hubs[i].StartLine != hubs[j].StartLine {
			return hubs[i].StartLine < hubs[j].StartLine
		}
		return hubs[i].UID < hubs[j].UID
	})
	return hubs, evidence
}

func sortModuleClusters(in []localgraph.ModuleCluster) []localgraph.ModuleCluster {
	clusters := make([]localgraph.ModuleCluster, len(in))
	copy(clusters, in)
	for i := range clusters {
		if clusters[i].Languages == nil {
			clusters[i].Languages = []string{}
		}
		if clusters[i].TopSymbols == nil {
			clusters[i].TopSymbols = []string{}
		}
	}
	sort.Slice(clusters, func(i, j int) bool {
		if clusters[i].IncomingRefs != clusters[j].IncomingRefs {
			return clusters[i].IncomingRefs > clusters[j].IncomingRefs
		}
		if clusters[i].SymbolCount != clusters[j].SymbolCount {
			return clusters[i].SymbolCount > clusters[j].SymbolCount
		}
		if clusters[i].FileCount != clusters[j].FileCount {
			return clusters[i].FileCount > clusters[j].FileCount
		}
		return clusters[i].ModulePath < clusters[j].ModulePath
	})
	return clusters
}

func fitRepoMapBudget(
	data RepoMapData,
	truth *apicontract.TruthEnvelope,
	parsedFields [][]string,
	maxBytes int,
) (apicontract.ResponseEnvelope, bool, error) {
	origHubs := len(data.Hubs)
	origClusters := len(data.Clusters)
	metadataStripped := false

	measure := func(d RepoMapData, t *apicontract.TruthEnvelope) (apicontract.ResponseEnvelope, int, error) {
		tCopy := *t
		var omissions []apicontract.TruthOmission
		if len(d.Clusters) < origClusters {
			omissions = append(omissions, apicontract.TruthOmission{
				Section: "clusters",
				Detail:  "response_byte_budget",
				Total:   origClusters,
			})
		}
		if len(d.Hubs) < origHubs {
			omissions = append(omissions, apicontract.TruthOmission{
				Section: "hubs",
				Detail:  "response_byte_budget",
				Total:   origHubs,
			})
		}
		if metadataStripped {
			omissions = append(omissions, apicontract.TruthOmission{
				Section: "metadata",
				Detail:  "response_byte_budget",
				Total:   2,
			})
		}
		tCopy.Omissions = omissions
		if len(omissions) > 0 {
			tCopy.Truncated = true
			tCopy.Level = apicontract.TruthLevelPartial
		} else {
			tCopy.Truncated = false
		}

		// Converge ByteSize and EstimatedTokens against the serialized envelope length.
		var env apicontract.ResponseEnvelope
		var rawLen int
		for i := 0; i < 4; i++ {
			payload, err := projectDataList(d, "hubs", parsedFields)
			if err != nil {
				return apicontract.ResponseEnvelope{}, 0, err
			}
			env = apicontract.ResponseEnvelope{Data: payload, Truth: &tCopy}
			raw, err := json.Marshal(env)
			if err != nil {
				return apicontract.ResponseEnvelope{}, 0, fmt.Errorf("marshal repo map envelope: %w", err)
			}
			rawLen = len(raw)
			if d.ByteSize == rawLen && d.EstimatedTokens == rawLen/4 {
				return env, rawLen, nil
			}
			d.ByteSize = rawLen
			d.EstimatedTokens = rawLen / 4
		}
		return env, rawLen, nil
	}

	env, size, err := measure(data, truth)
	if err != nil {
		return apicontract.ResponseEnvelope{}, false, err
	}

	for size > maxBytes && (len(data.Clusters) > 0 || len(data.Hubs) > 0) {
		if len(data.Hubs) > 0 && (len(data.Clusters) == 0 || (len(data.Hubs) > len(data.Clusters) && len(data.Hubs) > 3)) {
			data.Hubs = data.Hubs[:len(data.Hubs)-1]
		} else {
			data.Clusters = data.Clusters[:len(data.Clusters)-1]
		}
		env, size, err = measure(data, truth)
		if err != nil {
			return apicontract.ResponseEnvelope{}, true, err
		}
	}

	// If even empty hubs/clusters exceed a very tight maxBytes, strip optional metadata.
	if size > maxBytes {
		data.WorktreeRoot = ""
		data.Languages = nil
		metadataStripped = true
		env, _, err = measure(data, truth)
		if err != nil {
			return apicontract.ResponseEnvelope{}, true, err
		}
	}

	budgetCut := env.Truth != nil && len(env.Truth.Omissions) > 0
	return env, budgetCut, nil
}
