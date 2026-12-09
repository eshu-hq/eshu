// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"fmt"
	"strings"

	observabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/observability/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

func buildDeclaredOrAppliedAsset(env facts.Envelope) (pgobs.Asset, bool, error) {
	switch env.FactKind {
	case facts.ObservabilityDeclaredFolderFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredFolder(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.FolderUID), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "folder", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), "grafana"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredDashboardFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredDashboard(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.DashboardUID), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "dashboard", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), "grafana"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredDatasourceFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredDatasource(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.DatasourceUID), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "datasource", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), "grafana"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredAlertRuleFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredAlertRule(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.AlertRuleUID), deref(v.ProviderObjectUID), ruleFallbackUID(deref(v.RuleGroup), deref(v.RuleName)), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "alert_rule", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), "grafana"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredMetricRuleFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredMetricRule(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.AlertRuleUID), deref(v.ProviderObjectUID), ruleFallbackUID(deref(v.RuleGroup), deref(v.RuleName)), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "alert_rule", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), deref(v.BackendKind), "prometheus"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredScrapeConfigFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredScrapeConfig(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.ResourceName), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "scrape_target", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), deref(v.BackendKind), "prometheus"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredMetricRouteFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredMetricRoute(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.PipelineName), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "declared_route", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), deref(v.BackendKind), "prometheus"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredLogRouteFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredLogRoute(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.PipelineName), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "declared_route", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), "loki"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredTraceRouteFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredTraceRoute(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.PipelineName), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "declared_route", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), "tempo"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityAppliedResourceFactKind:
		v, err := schemadecode.DecodeObservabilityAppliedResource(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.ResourceIdentity), deref(v.ResourceName), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "applied_resource", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), deref(v.SourceKind), "kubernetes"), "applied", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityAppliedSyncStateFactKind:
		v, err := schemadecode.DecodeObservabilityAppliedSyncState(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.AppName), deref(v.ResourceIdentity), deref(v.ProviderObjectUID), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "applied_resource", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), deref(v.SourceKind), "argocd"), "applied", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	default:
		return pgobs.Asset{}, false, nil
	}
}

func simpleDeclaredAsset(env facts.Envelope, kind, sourceInstanceID, uid, provider, sourceClass, serviceRef, serviceHints string) pgobs.Asset {
	return pgobs.Asset{
		AssetID:           assetKey(kind, sourceInstanceID, uid),
		FencingToken:      env.FencingToken,
		AssetKind:         kind,
		Provider:          provider,
		SourceClass:       sourceClass,
		SourceInstanceID:  strings.TrimSpace(sourceInstanceID),
		ProviderObjectUID: uid,
		Title:             uid,
		Name:              uid,
		ServiceName:       firstNonBlank(serviceRef, serviceHints),
		ObservedAt:        env.ObservedAt,
	}
}

// ruleFallbackUID joins the non-blank rule identity anchors (namespace,
// file, group, name — whichever the caller has) into one stable uid for a
// rule fact that carries no provider object uid. A bare rule name is not
// unique: Prometheus and Mimir allow the same alert name in different
// groups, files, and namespaces of one source instance.
func ruleFallbackUID(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "/")
}

func assetKey(kind, sourceInstanceID, uid string) string {
	return fmt.Sprintf("%s:%s:%s", strings.TrimSpace(kind), strings.TrimSpace(sourceInstanceID), strings.TrimSpace(uid))
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func setIfNonEmpty(dst map[string]any, key, value string) {
	if strings.TrimSpace(value) != "" {
		dst[key] = strings.TrimSpace(value)
	}
}

func labelValueFromSets(sets []observabilityv1.LabelValueSet, names ...string) string {
	for _, want := range names {
		for _, s := range sets {
			if strings.EqualFold(strings.TrimSpace(s.Name), want) && len(s.Values) > 0 {
				if v := strings.TrimSpace(s.Values[0]); v != "" {
					return v
				}
			}
		}
	}
	return ""
}
