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

func buildAsset(env facts.Envelope) (pgobs.Asset, bool, error) {
	switch env.FactKind {
	case facts.ObservabilitySourceInstanceFactKind:
		v, err := schemadecode.DecodeObservabilitySourceInstance(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildSourceInstance(env, v), true, nil
	case facts.ObservabilityObservedDashboardFactKind:
		v, err := schemadecode.DecodeObservabilityObservedDashboard(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildObservedDashboard(env, v), true, nil
	case facts.ObservabilityObservedRuleFactKind:
		v, err := schemadecode.DecodeObservabilityObservedRule(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildObservedRule(env, v), true, nil
	case facts.ObservabilityObservedTargetFactKind:
		v, err := schemadecode.DecodeObservabilityObservedTarget(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildObservedTarget(env, v), true, nil
	case facts.ObservabilityObservedLogSignalFactKind:
		v, err := schemadecode.DecodeObservabilityObservedLogSignal(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildObservedLogSignal(env, v), true, nil
	case facts.ObservabilityObservedTraceSignalFactKind:
		v, err := schemadecode.DecodeObservabilityObservedTraceSignal(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildObservedTraceSignal(env, v), true, nil
	case facts.ObservabilityContactPointFactKind:
		v, err := schemadecode.DecodeObservabilityContactPoint(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildContactPoint(env, v), true, nil
	case facts.ObservabilityActiveAlertFactKind:
		v, err := schemadecode.DecodeObservabilityActiveAlert(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildActiveAlert(env, v), true, nil
	case facts.ObservabilityServiceGraphEdgeFactKind:
		v, err := schemadecode.DecodeObservabilityServiceGraphEdge(env)
		if err != nil {
			return pgobs.Asset{}, false, err
		}
		return buildServiceGraphEdge(env, v), true, nil
	default:
		return buildDeclaredOrAppliedAsset(env)
	}
}

func buildSourceInstance(env facts.Envelope, v observabilityv1.SourceInstance) pgobs.Asset {
	kind := "source_instance"
	if deref(v.DatasourceType) != "" || strings.EqualFold(deref(v.ResourceClass), "datasource") {
		kind = "datasource"
	}
	uid := firstNonBlank(deref(v.ProviderObjectUID), deref(v.DatasourceUID), v.SourceInstanceID)
	name := firstNonBlank(deref(v.Name), uid)
	summary := map[string]any{}
	setIfNonEmpty(summary, "datasource_type", deref(v.DatasourceType))
	setIfNonEmpty(summary, "access", deref(v.Access))
	if v.IsDefault != nil {
		summary["is_default"] = *v.IsDefault
	}
	return pgobs.Asset{
		AssetID:           assetKey(kind, v.SourceInstanceID, uid),
		FencingToken:      env.FencingToken,
		AssetKind:         kind,
		Provider:          firstNonBlank(deref(v.Provider), deref(v.SourceKind), "observability"),
		SourceClass:       firstNonBlank(deref(v.SourceClass), "observed"),
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: uid,
		Title:             name,
		Name:              name,
		SanitizedURL:      deref(v.SanitizedURL),
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}

func buildObservedDashboard(env facts.Envelope, v observabilityv1.ObservedDashboard) pgobs.Asset {
	rc := strings.ToLower(firstNonBlank(deref(v.ObservabilityResourceClass), deref(v.ResourceClass)))
	kind := "dashboard"
	switch {
	case rc == "folder":
		kind = "folder"
	case rc == "datasource" || deref(v.DatasourceType) != "":
		kind = "datasource"
	}
	uid := firstNonBlank(v.ProviderObjectUID, deref(v.DashboardUID), deref(v.FolderUID), deref(v.DatasourceUID))
	title := firstNonBlank(deref(v.Title), uid)
	serviceName := firstNonBlank(deref(v.ServiceRef), deref(v.ServiceHints), labelValueFromSets(v.ReferencedLabels, "service", "app"))
	namespace := labelValueFromSets(v.ReferencedLabels, "namespace")
	cluster := labelValueFromSets(v.ReferencedLabels, "cluster")
	summary := map[string]any{}
	if v.PanelCount != nil {
		summary["panel_count"] = *v.PanelCount
	}
	if len(v.DatasourceNames) > 0 {
		summary["datasource_names"] = v.DatasourceNames
	}
	if len(v.DatasourceTypes) > 0 {
		summary["datasource_types"] = v.DatasourceTypes
	}
	if len(v.ReferencedQueries) > 0 {
		summary["referenced_queries"] = v.ReferencedQueries
	}
	setIfNonEmpty(summary, "datasource_type", deref(v.DatasourceType))
	setIfNonEmpty(summary, "access", deref(v.Access))
	setIfNonEmpty(summary, "updated_at", deref(v.UpdatedAt))
	if v.IsDefault != nil {
		summary["is_default"] = *v.IsDefault
	}
	return pgobs.Asset{
		AssetID:           assetKey(kind, v.SourceInstanceID, uid),
		FencingToken:      env.FencingToken,
		AssetKind:         kind,
		Provider:          firstNonBlank(deref(v.Provider), deref(v.SourceKind), "grafana"),
		SourceClass:       firstNonBlank(deref(v.SourceClass), "observed"),
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: uid,
		Title:             title,
		Name:              title,
		FolderTitle:       deref(v.FolderTitle),
		ServiceName:       serviceName,
		Namespace:         namespace,
		ClusterName:       cluster,
		SanitizedURL:      deref(v.SanitizedURL),
		Tags:              v.Tags,
		DatasourceUIDs:    v.DatasourceUIDs,
		ReferencedMetrics: v.ReferencedMetrics,
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}

func buildObservedRule(env facts.Envelope, v observabilityv1.ObservedRule) pgobs.Asset {
	kind := "alert_rule"
	if strings.EqualFold(deref(v.RuleType), "recording") {
		kind = "recording_rule"
	}
	uid := firstNonBlank(deref(v.ProviderObjectUID), deref(v.AlertRuleUID))
	if uid == "" {
		// No provider uid (the Mimir/Prometheus ruler shape): a rule name is
		// only unique inside its namespace/file/group, so qualify the name
		// with those anchors instead of keying every same-named rule in the
		// instance onto one asset row.
		uid = RuleFallbackUID(
			deref(v.Namespace),
			deref(v.File),
			firstNonBlank(deref(v.GroupName), deref(v.RuleGroup)),
			firstNonBlank(deref(v.RuleName), deref(v.Title)),
		)
	}
	uid = firstNonBlank(uid, env.StableFactKey, env.FactID)
	title := firstNonBlank(deref(v.Title), deref(v.RuleName), uid)
	name := firstNonBlank(deref(v.RuleName), deref(v.Title), uid)
	serviceName := firstNonBlank(v.Labels["service"], v.Labels["app"], deref(v.ServiceRef), deref(v.ServiceHints), labelValueFromSets(v.ReferencedLabels, "service", "app"))
	namespace := firstNonBlank(deref(v.Namespace), v.Labels["namespace"], labelValueFromSets(v.ReferencedLabels, "namespace"))
	summary := map[string]any{}
	setIfNonEmpty(summary, "group_name", firstNonBlank(deref(v.GroupName), deref(v.RuleGroup)))
	setIfNonEmpty(summary, "file", deref(v.File))
	setIfNonEmpty(summary, "rule_type", deref(v.RuleType))
	setIfNonEmpty(summary, "expression", deref(v.Expression))
	setIfNonEmpty(summary, "for", deref(v.For))
	setIfNonEmpty(summary, "condition", deref(v.Condition))
	setIfNonEmpty(summary, "no_data_state", deref(v.NoDataState))
	setIfNonEmpty(summary, "exec_err_state", deref(v.ExecErrState))
	setIfNonEmpty(summary, "updated_at", deref(v.UpdatedAt))
	setIfNonEmpty(summary, "last_evaluation_at", deref(v.LastEvaluationAt))
	if v.ActiveAlertCount != nil {
		summary["active_alert_count"] = *v.ActiveAlertCount
	}
	if sanitized := SanitizeAnnotations(v.Annotations); len(sanitized) > 0 {
		summary["annotations"] = sanitized
	}
	return pgobs.Asset{
		AssetID:           assetKey(kind, v.SourceInstanceID, uid),
		FencingToken:      env.FencingToken,
		AssetKind:         kind,
		Provider:          firstNonBlank(deref(v.Provider), deref(v.BackendKind), deref(v.SourceKind), "prometheus"),
		SourceClass:       firstNonBlank(deref(v.SourceClass), "observed"),
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: uid,
		Title:             title,
		Name:              name,
		FolderTitle:       deref(v.FolderTitle),
		ServiceName:       serviceName,
		Namespace:         namespace,
		Environment:       v.Labels["env"],
		ClusterName:       v.Labels["cluster"],
		State:             deref(v.State),
		Severity:          v.Labels["severity"],
		SanitizedURL:      deref(v.SanitizedURL),
		DatasourceUIDs:    v.DatasourceUIDs,
		ReferencedMetrics: v.ReferencedMetrics,
		Labels:            v.Labels,
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}

func buildObservedTarget(env facts.Envelope, v observabilityv1.ObservedTarget) pgobs.Asset {
	uid := firstNonBlank(v.ProviderObjectUID, deref(v.Job), env.StableFactKey, env.FactID)
	job := firstNonBlank(deref(v.Job), v.Labels["job"], uid)
	summary := map[string]any{}
	setIfNonEmpty(summary, "scrape_pool", deref(v.ScrapePool))
	return pgobs.Asset{
		AssetID:           assetKey("scrape_target", v.SourceInstanceID, uid),
		FencingToken:      env.FencingToken,
		AssetKind:         "scrape_target",
		Provider:          firstNonBlank(deref(v.Provider), deref(v.BackendKind), deref(v.SourceKind), "prometheus"),
		SourceClass:       firstNonBlank(deref(v.SourceClass), "observed"),
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: uid,
		Title:             job,
		Name:              job,
		ServiceName:       firstNonBlank(v.Labels["service"], v.Labels["app"], labelValueFromSets(v.DiscoveredLabelValues, "service")),
		Namespace:         firstNonBlank(v.Labels["namespace"], labelValueFromSets(v.DiscoveredLabelValues, "namespace")),
		Environment:       v.Labels["env"],
		ClusterName:       firstNonBlank(v.Labels["cluster"], labelValueFromSets(v.DiscoveredLabelValues, "cluster")),
		State:             deref(v.Health),
		SanitizedURL:      deref(v.SanitizedScrapeURL),
		Labels:            v.Labels,
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}

func buildObservedLogSignal(env facts.Envelope, v observabilityv1.ObservedLogSignal) pgobs.Asset {
	uid := firstNonBlank(v.ProviderObjectUID, env.StableFactKey, env.FactID)
	serviceName := firstNonBlank(v.StreamLabels["service_name"], v.StreamLabels["service"], v.StreamLabels["app"], labelValueFromSets(v.DiscoveredLabelValues, "service", "app"))
	namespace := firstNonBlank(v.StreamLabels["namespace"], labelValueFromSets(v.DiscoveredLabelValues, "namespace"))
	title := firstNonBlank(serviceName, v.StreamLabels["job"], uid)
	summary := map[string]any{}
	if v.VolumeBytes != nil {
		summary["volume_bytes"] = *v.VolumeBytes
	}
	if v.VolumeStreams != nil {
		summary["volume_streams"] = *v.VolumeStreams
	}
	if v.VolumeEntries != nil {
		summary["volume_entries"] = *v.VolumeEntries
	}
	setIfNonEmpty(summary, "last_seen_at", deref(v.LastSeenAt))
	setIfNonEmpty(summary, "last_evaluation_at", deref(v.LastEvaluationAt))
	return pgobs.Asset{
		AssetID:           assetKey("log_stream", v.SourceInstanceID, uid),
		FencingToken:      env.FencingToken,
		AssetKind:         "log_stream",
		Provider:          firstNonBlank(deref(v.Provider), deref(v.SourceKind), "loki"),
		SourceClass:       firstNonBlank(deref(v.SourceClass), "observed"),
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: uid,
		Title:             title,
		Name:              title,
		ServiceName:       serviceName,
		Namespace:         namespace,
		ClusterName:       v.StreamLabels["cluster"],
		Labels:            v.StreamLabels,
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}

func buildObservedTraceSignal(env facts.Envelope, v observabilityv1.ObservedTraceSignal) pgobs.Asset {
	uid := firstNonBlank(v.ProviderObjectUID, deref(v.ServiceName), env.StableFactKey, env.FactID)
	serviceName := firstNonBlank(deref(v.ServiceName), v.ResourceTags["service.name"], labelValueFromSets(v.DiscoveredTagValues, "service.name"))
	namespace := firstNonBlank(deref(v.K8sNamespaceName), deref(v.ServiceNamespace), v.ResourceTags["k8s.namespace.name"])
	title := firstNonBlank(serviceName, deref(v.TagName), uid)
	summary := map[string]any{}
	setIfNonEmpty(summary, "service_namespace", deref(v.ServiceNamespace))
	setIfNonEmpty(summary, "k8s_deployment_name", deref(v.K8sDeploymentName))
	setIfNonEmpty(summary, "tag_scope", deref(v.TagScope))
	return pgobs.Asset{
		AssetID:           assetKey("traced_service", v.SourceInstanceID, uid),
		FencingToken:      env.FencingToken,
		AssetKind:         "traced_service",
		Provider:          firstNonBlank(deref(v.Provider), deref(v.SourceKind), "tempo"),
		SourceClass:       firstNonBlank(deref(v.SourceClass), "observed"),
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: uid,
		Title:             title,
		Name:              title,
		ServiceName:       serviceName,
		Namespace:         namespace,
		Environment:       deref(v.DeploymentEnvironment),
		ClusterName:       deref(v.K8sClusterName),
		Labels:            v.ResourceTags,
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}

func buildContactPoint(env facts.Envelope, v observabilityv1.ContactPoint) pgobs.Asset {
	title := firstNonBlank(deref(v.Name), v.ContactPointUID)
	summary := map[string]any{}
	setIfNonEmpty(summary, "integration_type", deref(v.IntegrationType))
	setIfNonEmpty(summary, "target_identifier", deref(v.TargetIdentifier))
	setIfNonEmpty(summary, "updated_at", deref(v.UpdatedAt))
	if v.IsDefault != nil {
		summary["is_default"] = *v.IsDefault
	}
	if v.DisableResolveMessage != nil {
		summary["disable_resolve_message"] = *v.DisableResolveMessage
	}
	if len(v.Routes) > 0 {
		summary["routes"] = v.Routes
	}
	return pgobs.Asset{
		AssetID:           assetKey("contact_point", v.SourceInstanceID, v.ContactPointUID),
		FencingToken:      env.FencingToken,
		AssetKind:         "contact_point",
		Provider:          firstNonBlank(deref(v.Provider), "grafana"),
		SourceClass:       "observed",
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: strings.TrimSpace(v.ContactPointUID),
		Title:             title,
		Name:              title,
		Labels:            v.RouteMatchers,
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}

func buildActiveAlert(env facts.Envelope, v observabilityv1.ActiveAlert) pgobs.Asset {
	title := firstNonBlank(deref(v.RuleName), v.AlertUID)
	serviceName := firstNonBlank(v.Labels["service"], v.Labels["app"])
	namespace := v.Labels["namespace"]
	severity := firstNonBlank(deref(v.Severity), v.Labels["severity"])
	summary := map[string]any{}
	setIfNonEmpty(summary, "fingerprint", deref(v.Fingerprint))
	setIfNonEmpty(summary, "rule_uid", deref(v.RuleUID))
	setIfNonEmpty(summary, "group_name", deref(v.GroupName))
	setIfNonEmpty(summary, "active_at", deref(v.ActiveAt))
	setIfNonEmpty(summary, "updated_at", deref(v.UpdatedAt))
	setIfNonEmpty(summary, "value", deref(v.Value))
	if sanitized := SanitizeAnnotations(v.Annotations); len(sanitized) > 0 {
		summary["annotations"] = sanitized
	}
	return pgobs.Asset{
		AssetID:           assetKey("active_alert", v.SourceInstanceID, v.AlertUID),
		FencingToken:      env.FencingToken,
		AssetKind:         "active_alert",
		Provider:          firstNonBlank(deref(v.Provider), "grafana"),
		SourceClass:       "observed",
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: strings.TrimSpace(v.AlertUID),
		Title:             title,
		Name:              title,
		ServiceName:       serviceName,
		Namespace:         namespace,
		Environment:       v.Labels["env"],
		ClusterName:       v.Labels["cluster"],
		State:             deref(v.State),
		Severity:          severity,
		SanitizedURL:      deref(v.SanitizedGeneratorURL),
		Labels:            v.Labels,
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}

func buildServiceGraphEdge(env facts.Envelope, v observabilityv1.ServiceGraphEdge) pgobs.Asset {
	clientNS := deref(v.ClientNamespace)
	serverNS := deref(v.ServerNamespace)
	connType := deref(v.ConnectionType)
	edgeUID := fmt.Sprintf("%s/%s->%s/%s:%s", clientNS, strings.TrimSpace(v.ClientService), serverNS, strings.TrimSpace(v.ServerService), connType)
	title := fmt.Sprintf("%s -> %s", strings.TrimSpace(v.ClientService), strings.TrimSpace(v.ServerService))
	summary := map[string]any{
		"client_service": strings.TrimSpace(v.ClientService),
		"server_service": strings.TrimSpace(v.ServerService),
	}
	setIfNonEmpty(summary, "client_namespace", clientNS)
	setIfNonEmpty(summary, "server_namespace", serverNS)
	setIfNonEmpty(summary, "connection_type", connType)
	if v.RequestRate != nil {
		summary["request_rate"] = *v.RequestRate
	}
	if v.ErrorRate != nil {
		summary["error_rate"] = *v.ErrorRate
	}
	if v.RequestCount != nil {
		summary["request_count"] = *v.RequestCount
	}
	if v.ErrorCount != nil {
		summary["error_count"] = *v.ErrorCount
	}
	if v.P95LatencyMs != nil {
		summary["p95_latency_ms"] = *v.P95LatencyMs
	}
	if v.WindowSeconds != nil {
		summary["window_seconds"] = *v.WindowSeconds
	}
	return pgobs.Asset{
		AssetID:           assetKey("service_graph_edge", v.SourceInstanceID, edgeUID),
		FencingToken:      env.FencingToken,
		AssetKind:         "service_graph_edge",
		Provider:          firstNonBlank(deref(v.Provider), "tempo"),
		SourceClass:       "observed",
		SourceInstanceID:  strings.TrimSpace(v.SourceInstanceID),
		ProviderObjectUID: edgeUID,
		Title:             title,
		Name:              title,
		ServiceName:       strings.TrimSpace(v.ServerService),
		Namespace:         firstNonBlank(serverNS, clientNS),
		MetadataSummary:   summary,
		ObservedAt:        env.ObservedAt,
	}
}
