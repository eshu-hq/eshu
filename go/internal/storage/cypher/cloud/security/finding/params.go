// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type existingCandidate struct {
	UID                     string
	ScopeID                 string
	SourceService           string
	GenerationID            string
	SourceContributionsJSON string
}

func recString(rec map[string]any, k string) string {
	v, _ := rec[k].(string)
	return v
}

func decodeCandidateRow(rec map[string]any) existingCandidate {
	return existingCandidate{
		UID:                     recString(rec, "uid"),
		ScopeID:                 recString(rec, "scope_id"),
		SourceService:           recString(rec, "source_service"),
		GenerationID:            recString(rec, "generation_id"),
		SourceContributionsJSON: recString(rec, "source_contributions_json"),
	}
}

func parseExistingContributions(cand existingCandidate) map[string]Contribution {
	out := make(map[string]Contribution)
	if strings.TrimSpace(cand.SourceContributionsJSON) != "" {
		_ = json.Unmarshal([]byte(cand.SourceContributionsJSON), &out)
	}
	if len(out) == 0 && cand.UID != "" && cand.ScopeID != "" && cand.SourceService != "" {
		out[ContributionKey(cand.ScopeID, cand.SourceService)] = Contribution{
			ScopeID:       cand.ScopeID,
			SourceService: strings.ToLower(strings.TrimSpace(cand.SourceService)),
			GenerationID:  cand.GenerationID,
		}
	}
	return out
}

func buildNodeRowParams(r Row) (map[string]any, error) {
	var actionJSON, actorJSON, resourcesJSON any
	var actorRemoteIP, actorPrincipalARN, actorAccessKeyID, actorRoleSessionName any
	if r.ActionSummary != nil {
		b, err := json.Marshal(r.ActionSummary)
		if err != nil {
			return nil, fmt.Errorf("marshal action_summary for %q: %w", r.UID, err)
		}
		actionJSON = string(b)
	}
	if r.ActorSummary != nil {
		b, err := json.Marshal(r.ActorSummary)
		if err != nil {
			return nil, fmt.Errorf("marshal actor_summary for %q: %w", r.UID, err)
		}
		actorJSON = string(b)
		actorRemoteIP = optTrimmedStringParam(r.ActorSummary.RemoteIP)
		actorPrincipalARN = optTrimmedStringParam(r.ActorSummary.PrincipalARN)
		actorAccessKeyID = optTrimmedStringParam(r.ActorSummary.AccessKeyID)
		actorRoleSessionName = optTrimmedStringParam(r.ActorSummary.RoleSessionName)
	}
	if len(r.AffectedResourceEdges) > 0 {
		b, err := json.Marshal(r.AffectedResourceEdges)
		if err != nil {
			return nil, fmt.Errorf("marshal affected_resources for %q: %w", r.UID, err)
		}
		resourcesJSON = string(b)
	}
	sourceServices := slices.Clone(r.SourceServices)
	if len(sourceServices) == 0 && r.SourceService != "" {
		sourceServices = []string{r.SourceService}
	}
	scopeIDs := slices.Clone(r.ScopeIDs)
	if len(scopeIDs) == 0 && r.ScopeID != "" {
		scopeIDs = []string{r.ScopeID}
	}
	return map[string]any{
		"uid":                       r.UID,
		"provider":                  r.Provider,
		"source_service":            r.SourceService,
		"source_services":           sourceServices,
		"account_id":                r.AccountID,
		"region":                    r.Region,
		"finding_id":                r.FindingID,
		"dedup_key":                 r.DedupKey,
		"finding_type":              r.FindingType,
		"severity_label":            r.SeverityLabel,
		"severity_rank":             r.SeverityRank,
		"record_state":              r.RecordState,
		"collector_instance_id":     optStringParam(r.CollectorInstanceID),
		"product_name":              optStringParam(r.ProductName),
		"finding_arn":               optStringParam(r.FindingARN),
		"detector_id":               optStringParam(r.DetectorID),
		"category":                  optStringParam(r.Category),
		"title":                     optStringParam(r.Title),
		"severity_score":            optFloat64Param(r.SeverityScore),
		"workflow_status":           optStringParam(r.WorkflowStatus),
		"first_seen_at":             optCanonicalTimestampParam(r.FirstSeenAt),
		"last_seen_at":              optCanonicalTimestampParam(r.LastSeenAt),
		"event_count":               optInt64Param(r.EventCount),
		"action_type":               optStringParam(r.ActionType),
		"action_summary_json":       actionJSON,
		"actor_summary_json":        actorJSON,
		"actor_remote_ip":           actorRemoteIP,
		"actor_principal_arn":       actorPrincipalARN,
		"actor_access_key_id":       actorAccessKeyID,
		"actor_role_session_name":   actorRoleSessionName,
		"is_sample":                 optBoolParam(r.IsSample),
		"affected_resources_json":   resourcesJSON,
		"console_url":               optStringParam(r.ConsoleURL),
		"fix_available":             optBoolParam(r.FixAvailable),
		"exploit_available":         optBoolParam(r.ExploitAvailable),
		"epss_score":                optFloat64Param(r.EPSSScore),
		"cve_id":                    optStringParam(r.CVEID),
		"package_name":              optStringParam(r.PackageName),
		"installed_version":         optStringParam(r.InstalledVersion),
		"fixed_version":             optStringParam(r.FixedVersion),
		"remediation_action":        optStringParam(r.RemediationAction),
		"archived_count":            optInt64Param(r.ArchivedCount),
		"platform":                  optStringParam(r.Platform),
		"image_digest":              optStringParam(r.ImageDigest),
		"scope_id":                  r.ScopeID,
		"scope_ids":                 scopeIDs,
		"source_contributions_json": r.SourceContributionsJSON,
		"generation_id":             r.GenerationID,
		"evidence_source":           EvidenceSource,
	}, nil
}

func optStringParam(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func optCanonicalTimestampParam(p *string) any {
	if p == nil {
		return nil
	}
	return secfinding.CanonicalizeTimestamp(*p)
}

func optTrimmedStringParam(p *string) any {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return v
}

func optFloat64Param(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func optInt64Param(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func optBoolParam(p *bool) any {
	if p == nil {
		return nil
	}
	return *p
}

func buildEdgeRowParams(r Row, fallbackScopeID, fallbackGenID string) []map[string]any {
	if len(r.AffectedResourceEdges) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(r.AffectedResourceEdges))
	for _, edge := range r.AffectedResourceEdges {
		resUID := strings.TrimSpace(edge.ResourceUID)
		if resUID == "" {
			continue
		}
		ownerScope := strings.TrimSpace(r.ScopeID)
		if ownerScope == "" {
			ownerScope = fallbackScopeID
		}
		ownerSource := r.SourceService
		ownerGen := strings.TrimSpace(r.GenerationID)
		if ownerGen == "" {
			ownerGen = fallbackGenID
		}
		if owner, ok := PreferredContributorForResource(r.Contributions, resUID); ok {
			if s := strings.TrimSpace(owner.ScopeID); s != "" {
				ownerScope = s
			}
			if s := strings.TrimSpace(owner.SourceService); s != "" {
				ownerSource = s
			}
			if s := strings.TrimSpace(owner.GenerationID); s != "" {
				ownerGen = s
			}
		}
		out = append(out, map[string]any{
			"finding_uid":     r.UID,
			"resource_uid":    resUID,
			"resource_type":   edge.ResourceType,
			"resource_arn":    edge.ResourceARN,
			"resource_id":     edge.ResourceID,
			"platform":        edge.Platform,
			"image_digest":    edge.ImageDigest,
			"scope_id":        ownerScope,
			"source_service":  ownerSource,
			"generation_id":   ownerGen,
			"evidence_source": EvidenceSource,
		})
	}
	return out
}

func buildImageEdgeRowParams(r Row, fallbackScopeID, fallbackGenID string) []map[string]any {
	if len(r.AffectedImageEdges) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(r.AffectedImageEdges))
	for _, img := range r.AffectedImageEdges {
		digest := strings.ToLower(strings.TrimSpace(img.ImageDigest))
		imgUID := strings.TrimSpace(img.ImageUID)
		if digest == "" || imgUID == "" {
			continue
		}
		ownerScope := strings.TrimSpace(r.ScopeID)
		if ownerScope == "" {
			ownerScope = fallbackScopeID
		}
		ownerSource := r.SourceService
		ownerGen := strings.TrimSpace(r.GenerationID)
		if ownerGen == "" {
			ownerGen = fallbackGenID
		}
		if owner, ok := PreferredContributorForImage(r.Contributions, digest, img.ImageUID); ok {
			if s := strings.TrimSpace(owner.ScopeID); s != "" {
				ownerScope = s
			}
			if s := strings.TrimSpace(owner.SourceService); s != "" {
				ownerSource = s
			}
			if s := strings.TrimSpace(owner.GenerationID); s != "" {
				ownerGen = s
			}
		}
		out = append(out, map[string]any{
			"finding_uid":     r.UID,
			"image_digest":    digest,
			"image_uid":       strings.TrimSpace(img.ImageUID),
			"platform":        strings.TrimSpace(img.Platform),
			"repository_name": strings.TrimSpace(img.RepositoryName),
			"scope_id":        ownerScope,
			"source_service":  ownerSource,
			"generation_id":   ownerGen,
			"evidence_source": EvidenceSource,
		})
	}
	return out
}

func buildDowngradeEdgeRetractStmt(cypher string, uids, keepKeys []string, sourceService, generationID string) sourcecypher.Statement {
	params := map[string]any{
		"uids":                                 uids,
		"source_service":                       sourceService,
		"generation_id":                        generationID,
		"evidence_source":                      EvidenceSource,
		sourcecypher.StatementMetadataPhaseKey: phaseName,
		sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"edge=%s reconcile uids=%d source=%s generation=%s",
			edgeLabel, len(uids), sourceService, generationID,
		),
	}
	if len(keepKeys) > 0 {
		params["keepkeys"] = keepKeys
	}
	return sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     cypher,
		Parameters: params,
	}
}

func buildRetractEdgesStmt(cypher string, scopeIDs, uids []string, sourceService, generationID string) sourcecypher.Statement {
	params := map[string]any{
		"scope_ids":                                  scopeIDs,
		"source_service":                             sourceService,
		"generation_id":                              generationID,
		"evidence_source":                            EvidenceSource,
		sourcecypher.StatementMetadataPhaseKey:       phaseName,
		sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"edge=%s delete scopes=%d source=%s generation=%s",
			edgeLabel, len(scopeIDs), sourceService, generationID,
		),
	}
	if len(uids) > 0 {
		params["uids"] = uids
	}
	return sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     cypher,
		Parameters: params,
	}
}

func buildBatchStatements(cypher string, rows []map[string]any, batchSize int, label, summary string) []sourcecypher.Statement {
	var stmts []sourcecypher.Statement
	for start := 0; start < len(rows); start += batchSize {
		end := min(start+batchSize, len(rows))
		batch := rows[start:end]
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalUpsert,
			Cypher:    cypher,
			Parameters: map[string]any{
				"rows":                                 batch,
				sourcecypher.StatementMetadataPhaseKey: phaseName,
				sourcecypher.StatementMetadataEntityLabelKey: label,
				sourcecypher.StatementMetadataSummaryKey:     fmt.Sprintf("%s batch=%d", summary, len(batch)),
			},
		})
	}
	return stmts
}

func chunkStrings(in []string, size int) [][]string {
	if len(in) == 0 {
		return nil
	}
	var out [][]string
	for start := 0; start < len(in); start += size {
		end := min(start+size, len(in))
		out = append(out, in[start:end])
	}
	return out
}

func (w *GraphWriter) dispatchWrite(ctx context.Context, stmts []sourcecypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	if ge, ok := w.executor.(sourcecypher.GroupExecutor); ok {
		if err := ge.ExecuteGroup(ctx, stmts); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("execute cloud security finding batch: %w", err))
		}
		return nil
	}
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("execute cloud security finding statement: %w", err))
		}
	}
	return nil
}

func (w *GraphWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("retract cloud security finding statement: %w", err))
		}
	}
	return nil
}
