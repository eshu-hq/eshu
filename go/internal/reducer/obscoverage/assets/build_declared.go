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
		uid := firstNonBlank(deref(v.AlertRuleUID), deref(v.ProviderObjectUID), ruleFallbackUID("", "", deref(v.RuleGroup), deref(v.RuleName)), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "alert_rule", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), "grafana"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredMetricRuleFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredMetricRule(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.AlertRuleUID), deref(v.ProviderObjectUID), ruleFallbackUID("", "", deref(v.RuleGroup), deref(v.RuleName)), env.StableFactKey, env.FactID)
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

// ruleFallbackUID encodes the rule identity anchors (namespace, file,
// group, name) into one stable uid for a rule fact that carries no
// provider object uid. The encoding is injective: every position is kept
// (blanks stay blank segments) and each part percent-escapes "%" and "/"
// before the slash join, so anchors containing slashes (tenant paths,
// rule files) or shifting across positions can never produce the same
// uid for distinct rules. A bare rule name is not unique — Prometheus
// and Mimir allow the same alert name in different groups, files, and
// namespaces of one source instance — and an unescaped join would
// collapse (ns=a/b, group=c, name=d) with (ns=a, file=b, group=c,
// name=d). All-blank anchors return "" so callers fall through to their
// next identity fallback.
func ruleFallbackUID(parts ...string) string {
	escaped := make([]string, len(parts))
	anyNonBlank := false
	for i, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			anyNonBlank = true
		}
		trimmed = strings.ReplaceAll(trimmed, "%", "%25")
		escaped[i] = strings.ReplaceAll(trimmed, "/", "%2F")
	}
	if !anyNonBlank {
		return ""
	}
	return strings.Join(escaped, "/")
}

// assetKey joins the asset kind, source instance, and object uid into the
// store's per-scope row identity. Each part percent-escapes "%" and ":"
// before the colon join so the encoding stays injective: git-declared
// source instances are "repo:relative/path" (a colon is always present),
// and an unescaped join would collapse (instance=a:b, uid=c) with
// (instance=a, uid=b:c) onto one row under the store's
// (scope_id, asset_id) conflict key.
func assetKey(kind, sourceInstanceID, uid string) string {
	escape := func(part string) string {
		part = strings.ReplaceAll(strings.TrimSpace(part), "%", "%25")
		return strings.ReplaceAll(part, ":", "%3A")
	}
	return fmt.Sprintf("%s:%s:%s", escape(kind), escape(sourceInstanceID), escape(uid))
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
