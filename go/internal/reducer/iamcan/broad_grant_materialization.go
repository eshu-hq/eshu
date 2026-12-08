// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iamcan

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	// IAMBroadGrantEvidenceSource stamps IAMWildcardScope nodes and CAN_PERFORM_BROAD edges.
	IAMBroadGrantEvidenceSource = "reducer/iam-broad-grant"

	scopeKindAdminWildcard    = "admin_wildcard"
	scopeKindServiceWildcard  = "service_wildcard"
	scopeKindResourceWildcard = "resource_wildcard"
	scopeKindNotAction        = "not_action"
	scopeKindNotResource      = "not_resource"

	wildcardTierFullAdmin        = "full_admin"
	wildcardTierServiceFull      = "service_full"
	wildcardTierActionWildcard   = "action_wildcard"
	wildcardTierResourceWildcard = "resource_wildcard"
	wildcardTierNegatedSelector  = "negated_selector"

	broadGrantConfidenceTier = "broad_grant"
	broadGrantResolutionMode = "wildcard_pattern"
	broadGrantEvalScope      = "identity_policy"
)

// IAMBroadGrantWriter persists and retracts broad/wildcard IAM grants
// (:IAMWildcardScope nodes and :CAN_PERFORM_BROAD edges).
type IAMBroadGrantWriter interface {
	WriteIAMBroadGrants(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractIAMBroadGrants(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	RetractScopeIAMBroadGrants(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
}

func normalizeBroadStrings(values []string, lower bool) []string {
	seen := make(map[string]struct{}, len(values))
	var out []string
	for _, raw := range values {
		v := strings.TrimSpace(raw)
		if lower {
			v = strings.ToLower(v)
		}
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func setToSortedSlice(set map[string]struct{}) []string {
	if len(set) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func broadGrantKeyLess(a, b broadGrantKey) bool {
	if a.principalUID != b.principalUID {
		return a.principalUID < b.principalUID
	}
	if a.scopeKind != b.scopeKind {
		return a.scopeKind < b.scopeKind
	}
	if a.service != b.service {
		return a.service < b.service
	}
	if a.resourcePattern != b.resourcePattern {
		return a.resourcePattern < b.resourcePattern
	}
	return a.accountID < b.accountID
}

func commitIAMBroadGrants(
	ctx context.Context,
	writer IAMBroadGrantWriter,
	priorCheck reducercontract.PriorGenerationCheck,
	intent reducercontract.Intent,
	resourceEnvelopes []facts.Envelope,
	permissionEnvelopes []facts.Envelope,
	recommit bool,
) error {
	if writer == nil {
		return nil
	}
	rows, _, err := ExtractIAMBroadGrantRows(intent.ScopeID, resourceEnvelopes, permissionEnvelopes)
	if err != nil {
		return err
	}
	sameGenRefresh := recommit || intent.RequeueReason == string(telemetry.RequeueReasonCompletionWake)
	retract := reducercontract.RetractDecision{Reason: reducercontract.RetractReasonRecommit}
	if !sameGenRefresh {
		if retract, err = reducercontract.DecideFirstGenerationRetract(ctx, priorCheck, intent); err != nil {
			return fmt.Errorf("iam broad grant retract decision: %w", err)
		}
	}
	if sameGenRefresh {
		if err := writer.RetractScopeIAMBroadGrants(ctx, []string{intent.ScopeID}, intent.GenerationID, IAMBroadGrantEvidenceSource); err != nil {
			return fmt.Errorf("retract scope iam broad grants before refresh: %w", err)
		}
	}
	if len(rows) > 0 {
		if err := writer.WriteIAMBroadGrants(ctx, rows, intent.ScopeID, intent.GenerationID, IAMBroadGrantEvidenceSource); err != nil {
			return fmt.Errorf("write iam broad grants: %w", err)
		}
	}
	if !sameGenRefresh && !retract.Skip {
		if err := writer.RetractIAMBroadGrants(ctx, []string{intent.ScopeID}, intent.GenerationID, IAMBroadGrantEvidenceSource); err != nil {
			return fmt.Errorf("retract iam broad grants: %w", err)
		}
	}
	slog.InfoContext(
		ctx, "iam broad grant phase 2 completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.Int("broad_grant_count", len(rows)),
		slog.Bool("skip_retract", retract.Skip),
		slog.Bool("same_gen_refresh", sameGenRefresh),
	)
	return nil
}
