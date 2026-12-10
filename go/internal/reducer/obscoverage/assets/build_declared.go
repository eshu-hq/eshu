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
	annotationKeySplitRe = regexp.MustCompile(`[^a-z0-9]+`)
	embeddedURLRe        = regexp.MustCompile(`(?i)https?://[^\s<>"'()\[\]{}]+`)

	sensitiveAnnotationTokens = map[string]struct{}{
		"auth": {}, "authorization": {}, "bearer": {}, "cookie": {},
		"cred": {}, "credential": {}, "credentials": {}, "creds": {},
		"passwd": {}, "password": {}, "pwd": {}, "secret": {}, "secrets": {},
		"token": {}, "tokens": {}, "webhook": {}, "webhooks": {},
	}
	sensitiveAnnotationCompact = []string{
		"apikey", "routingkey", "integrationkey", "privatekey",
		"accesskey", "signingkey", "secretkey", "clientkey", "hmackey",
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

// SanitizeAnnotations returns a copy of raw with sensitive keys dropped and
// URL values (both standalone and embedded in prose such as Markdown links,
// parentheses, quotes, or key:url forms) stripped to scheme, host, and path
// (dropping userinfo, query strings, fragments, and webhook path tokens).
func SanitizeAnnotations(raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		key := strings.TrimSpace(k)
		if key == "" || isSensitiveAnnotationKey(key) {
			continue
		}
		cleaned := sanitizeAnnotationValue(key, v)
		if cleaned != "" {
			out[key] = cleaned
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isSensitiveAnnotationKey(key string) bool {
	lower := strings.ToLower(key)
	parts := annotationKeySplitRe.Split(lower, -1)
	var compact strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		if _, ok := sensitiveAnnotationTokens[p]; ok {
			return true
		}
		compact.WriteString(p)
	}
	joined := compact.String()
	for _, needle := range sensitiveAnnotationCompact {
		if strings.Contains(joined, needle) {
			return true
		}
	}
	for tok := range sensitiveAnnotationTokens {
		if len(tok) >= 5 && strings.Contains(joined, tok) {
			return true
		}
	}
	return false
}

func isWebhookSecretURL(parsed *url.URL) bool {
	host := strings.ToLower(parsed.Hostname())
	if _, ok := webhookSecretHosts[host]; ok {
		return true
	}
	lowerPath := strings.ToLower(parsed.Path)
	return strings.Contains(lowerPath, "/webhooks/") || strings.Contains(lowerPath, "/webhook/") || strings.HasPrefix(lowerPath, "/services/t")
}

func sanitizeParsedURL(raw string, dropOnWebhook bool) (string, bool) {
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

func sanitizeAnnotationValue(key, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lowerKey := strings.ToLower(key)
	lowerVal := strings.ToLower(trimmed)
	isURLField := strings.HasSuffix(lowerKey, "_url") || lowerKey == "url" || strings.HasSuffix(lowerKey, "_uri") || lowerKey == "uri"
	if isURLField || strings.HasPrefix(lowerVal, "http://") || strings.HasPrefix(lowerVal, "https://") {
		if !strings.ContainsAny(trimmed, " \t\r\n") {
			cleaned, ok := sanitizeParsedURL(trimmed, true)
			if !ok {
				return ""
			}
			return cleaned
		}
	}
	if strings.Contains(lowerVal, "http://") || strings.Contains(lowerVal, "https://") {
		failed := false
		replaced := embeddedURLRe.ReplaceAllStringFunc(trimmed, func(match string) string {
			// Trim trailing sentence punctuation before parsing, then re-attach.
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
			cleaned, ok := sanitizeParsedURL(body, false)
			if !ok {
				failed = true
				return ""
			}
			return cleaned + suffix
		})
		if failed || strings.Contains(replaced, "://") && strings.Contains(replaced, "@") {
			return ""
		}
		return strings.TrimSpace(replaced)
	}
	if isURLField {
		return ""
	}
	return trimmed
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
