// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"fmt"
	"net/url"
	"regexp"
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
		uid := firstNonBlank(deref(v.AlertRuleUID), deref(v.ProviderObjectUID), RuleFallbackUID("", "", deref(v.RuleGroup), firstNonBlank(deref(v.RuleName), deref(v.ResourceName))), env.StableFactKey, env.FactID)
		return simpleDeclaredAsset(env, "alert_rule", v.SourceInstanceID, uid, firstNonBlank(deref(v.Provider), "grafana"), "declared", deref(v.ServiceRef), deref(v.ServiceHints)), true, nil
	case facts.ObservabilityDeclaredMetricRuleFactKind:
		v, err := schemadecode.DecodeObservabilityDeclaredMetricRule(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		uid := firstNonBlank(deref(v.AlertRuleUID), deref(v.ProviderObjectUID), RuleFallbackUID("", "", deref(v.RuleGroup), firstNonBlank(deref(v.RuleName), deref(v.ResourceName))), env.StableFactKey, env.FactID)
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

// RuleFallbackUID encodes the rule identity anchors (namespace, file,
// group, name) into one stable uid for a rule fact that carries no
// provider object uid. Shared by both the Postgres assets projector and the
// Neo4j topology extractor so graph-bound rule lookups converge on the exact
// same asset_id even when anchors carry "/" or "%".
//
// The encoding is injective: every position is kept (blanks stay blank
// segments) and each part percent-escapes "%" and "/" before the slash join.
// All-blank anchors return "" so callers fall through to their next identity
// fallback.
func RuleFallbackUID(parts ...string) string {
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

var (
	anySchemeURLRe      = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s<>"'()\[\]{}]+`)
	schemelessAuthURLRe = regexp.MustCompile(`//[^\s<>"'()\[\]{}@]+@[^\s<>"'()\[\]{}]+`)

	// Closed allowlist of Prometheus/Mimir/Grafana alert annotation keys.
	// Keys outside these two sets are dropped by construction so arbitrary
	// secret/key/credential/callback annotations can never reach Postgres or APIs.
	allowedAnnotationURLKeys = map[string]struct{}{
		"runbook_url":       {},
		"dashboard_url":     {},
		"panel_url":         {},
		"playbook_url":      {},
		"documentation_url": {},
	}
	allowedAnnotationProseKeys = map[string]struct{}{
		"summary":     {},
		"description": {},
		"message":     {},
		"title":       {},
		"impact":      {},
		"action":      {},
	}
	webhookSecretHosts = map[string]struct{}{
		"hooks.slack.com":       {},
		"hooks.zapier.com":      {},
		"discord.com":           {},
		"discordapp.com":        {},
		"outlook.office.com":    {},
		"outlook.office365.com": {},
		"events.pagerduty.com":  {},
		"api.telegram.org":      {},
		"chat.googleapis.com":   {},
	}
)

// SanitizeAnnotations returns an allowlisted copy of raw. Only standard
// Prometheus/Mimir/Grafana structural annotation keys are retained; all other
// keys are dropped by construction. URL-typed keys retain only http(s)
// scheme+host+path (dropping userinfo, query, fragment, and webhook URLs); prose
// keys strip credentials/queries/fragments from embedded http(s) URLs and drop
// non-http(s) DSNs, schemeless credential URLs, and webhook token paths.
func SanitizeAnnotations(raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		key := strings.TrimSpace(k)
		lowerKey := strings.ToLower(key)
		var cleaned string
		switch {
		case isAllowedAnnotationURLKey(lowerKey):
			cleaned = sanitizeAnnotationURLField(v)
		case isAllowedAnnotationProseKey(lowerKey):
			cleaned = sanitizeAnnotationProseField(v)
		default:
			continue
		}
		if cleaned != "" {
			out[key] = cleaned
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isAllowedAnnotationURLKey(lowerKey string) bool {
	_, ok := allowedAnnotationURLKeys[lowerKey]
	return ok
}

func isAllowedAnnotationProseKey(lowerKey string) bool {
	_, ok := allowedAnnotationProseKeys[lowerKey]
	return ok
}

func isWebhookSecretURL(parsed *url.URL) bool {
	host := strings.ToLower(parsed.Hostname())
	if _, ok := webhookSecretHosts[host]; ok {
		return true
	}
	lowerPath := strings.ToLower(parsed.Path)
	return strings.Contains(lowerPath, "/webhooks/") ||
		strings.Contains(lowerPath, "/webhook/") ||
		strings.Contains(lowerPath, "/hooks/") ||
		strings.Contains(lowerPath, "/hook/")
}

func sanitizeParsedHTTPURL(raw string, dropOnWebhook bool) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if isWebhookSecretURL(parsed) {
		if dropOnWebhook {
			return "", false
		}
		return (&url.URL{Scheme: scheme, Host: parsed.Host}).String(), true
	}
	clean := url.URL{Scheme: scheme, Host: parsed.Host, Path: parsed.Path, RawPath: parsed.RawPath}
	return clean.String(), true
}

func sanitizeAnnotationURLField(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return ""
	}
	cleaned, ok := sanitizeParsedHTTPURL(trimmed, true)
	if !ok {
		return ""
	}
	return cleaned
}

func sanitizeAnnotationProseField(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	replaced := anySchemeURLRe.ReplaceAllStringFunc(trimmed, func(match string) string {
		suffix := ""
		body := match
		for len(body) > 0 {
			last := body[len(body)-1]
			if last == '.' || last == ',' || last == ';' || last == ':' || last == '!' {
				suffix = string(last) + suffix
				body = body[:len(body)-1]
				continue
			}
			break
		}
		cleaned, ok := sanitizeParsedHTTPURL(body, false)
		if !ok {
			// Non-http(s) DSNs (postgres://, ftp://, redis://, etc.) and
			// malformed URLs are stripped rather than leaked verbatim.
			return suffix
		}
		return cleaned + suffix
	})
	replaced = schemelessAuthURLRe.ReplaceAllString(replaced, "")
	return strings.TrimSpace(replaced)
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
