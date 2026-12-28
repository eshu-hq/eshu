// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"net/url"
	"strings"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/obscoverage/assets"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// addDatasourceEdge appends one QUERIES_DATASOURCE edge keyed on the exact
// datasource UID inside the same source instance.
func addDatasourceEdge(edges *[]map[string]any, sourceLabel, sourceUID, sourceInstanceID, datasourceUID string) {
	datasourceUID = strings.TrimSpace(datasourceUID)
	if datasourceUID == "" {
		return
	}
	*edges = append(*edges, map[string]any{
		"relationship_type": "QUERIES_DATASOURCE",
		"source_label":      sourceLabel,
		"target_label":      topologyLabelObservabilitySrc,
		"source_uid":        sourceUID,
		"target_key":        observabilityNodeUID(topologyLabelObservabilitySrc, sourceInstanceID, datasourceUID),
		"resolution_method": "exact_datasource_uid",
	})
}

// addWorkloadBridges appends the exact workload bridges for one source: the
// KubernetesWorkload bridge only on the full (cluster, namespace, name) key,
// and the canonical Workload bridge on the exact service name (the writer's
// uniqueness guard fails closed when the name is not unique in the graph).
func addWorkloadBridges(edges *[]map[string]any, relType, sourceLabel, sourceUID, cluster, namespace, service string) {
	if service == "" {
		return
	}
	if cluster != "" && namespace != "" {
		*edges = append(*edges, map[string]any{
			"relationship_type": relType,
			"source_label":      sourceLabel,
			"target_label":      "KubernetesWorkload",
			"source_uid":        sourceUID,
			"target_key":        service,
			"cluster":           cluster,
			"namespace":         namespace,
			"resolution_method": topologyResolutionExactLabelSet,
		})
	}
	*edges = append(*edges, map[string]any{
		"relationship_type": relType,
		"source_label":      sourceLabel,
		"target_label":      "Workload",
		"source_uid":        sourceUID,
		"target_key":        service,
		"resolution_method": "exact_workload_name_unique",
	})
}

// addNamespaceBridge appends one namespace bridge on the full
// (cluster, namespace) key only.
func addNamespaceBridge(edges *[]map[string]any, relType, sourceLabel, sourceUID, cluster, namespace string) {
	if cluster == "" || namespace == "" {
		return
	}
	*edges = append(*edges, map[string]any{
		"relationship_type": relType,
		"source_label":      sourceLabel,
		"target_label":      "KubernetesNamespace",
		"source_uid":        sourceUID,
		"target_key":        namespace,
		"cluster":           cluster,
		"namespace":         namespace,
		"resolution_method": "exact_cluster_namespace",
	})
}

// sanitizedRunbookURL renders a runbook_url annotation safe to store as a
// graph property: scheme, host, and path only. Userinfo, query, and
// fragment are dropped because annotations routinely carry credentials and
// tokens there, and the closed writer vocabulary screens property keys,
// not values. An unparseable or non-http(s) value sanitizes to "".
func sanitizedRunbookURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return ""
	}
	clean := url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path, RawPath: parsed.RawPath}
	return clean.String()
}

// runbookRepositoryURL extracts the repository root URL from a runbook_url
// annotation, canonicalized exactly as Repository.remote_url is stored
// ([repositoryidentity.NormalizeRemoteURL]: lower-case https, no port, no
// .git), or "" when the URL shape does not prove a repository root.
//
// Segmentation runs on the ESCAPED path, and any percent-escape inside a
// root segment fails closed: legitimate owner/repo path segments never
// need escaping, while a decoded segment can smuggle delimiters (%2F, %3F,
// %23) that truncation would turn into a different repository. The root is
// proven only by a strengthened file-view proof: "/blob/", "/tree/", or
// "/raw/" as the third segment after owner/repo with at least a ref and
// one file segment after it, or a GitLab "/-/blob/", "/-/tree/", or
// "/-/raw/" marker after a repository path of any group depth with the
// same ref-plus-file tail, or a bare exactly-two-segment owner/repo path.
// Host brand comes from exact DNS labels "github" or "gitlab". A known
// brand vetoes the other brand's proof even when it is the only proof, and
// decides when both proofs differ; an unknown host keeps one strengthened
// proof but fails closed when both differ. Bare multi-segment paths and
// any other deep path fail closed.
func runbookRepositoryURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" {
		return ""
	}
	segments := strings.FieldsFunc(parsed.EscapedPath(), func(r rune) bool { return r == '/' })
	isFileMarker := func(segment string) bool {
		return segment == "blob" || segment == "tree" || segment == "raw"
	}
	var hasGitHub, hasGitLab bool
	for _, label := range strings.Split(strings.ToLower(parsed.Hostname()), ".") {
		hasGitHub = hasGitHub || label == "github"
		hasGitLab = hasGitLab || label == "gitlab"
	}
	var githubRoot, gitlabRoot []string
	if len(segments) >= 5 && isFileMarker(segments[2]) {
		githubRoot = segments[:2]
	}
	for i := 2; i+1 < len(segments); i++ {
		if segments[i] == "-" && isFileMarker(segments[i+1]) && len(segments)-(i+2) >= 2 {
			gitlabRoot = segments[:i]
			break
		}
	}
	switch {
	case hasGitHub && hasGitLab:
		githubRoot, gitlabRoot = nil, nil
	case hasGitLab:
		githubRoot = nil
	case hasGitHub:
		gitlabRoot = nil
	}
	var root []string
	switch {
	case githubRoot != nil && gitlabRoot != nil && strings.Join(githubRoot, "/") != strings.Join(gitlabRoot, "/"):
		return ""
	case gitlabRoot != nil:
		root = gitlabRoot
	case githubRoot != nil:
		root = githubRoot
	case len(segments) == 2:
		root = segments
	default:
		return ""
	}
	for _, segment := range root {
		if strings.Contains(segment, "%") {
			return ""
		}
		if unescaped, uerr := url.PathUnescape(segment); uerr != nil || strings.ContainsAny(unescaped, "/?#") {
			return ""
		}
	}
	root[len(root)-1] = strings.TrimSuffix(root[len(root)-1], ".git")
	if root[len(root)-1] == "" {
		return ""
	}
	normalized := repositoryidentity.NormalizeRemoteURL("https://" + parsed.Hostname() + "/" + strings.Join(root, "/"))
	if !strings.HasPrefix(normalized, "https://") {
		return ""
	}
	return normalized
}

// extractTopologyRule handles one observed_rule fact: an AlertRule node for
// alerting rules (recording rules are not alert rules), its datasource,
// workload, namespace, and runbook-repository bridges.
func extractTopologyRule(env facts.Envelope, acc *topologyNodeAccumulator, edges *[]map[string]any, tally *observabilityTopologyTally) error {
	v, err := schemadecode.DecodeObservabilityObservedRule(env)
	if err != nil {
		return err
	}
	if strings.EqualFold(derefOr(v.RuleType), "recording") {
		tally.skipped++
		return nil
	}
	providerUID := topologyFirstNonBlank(derefOr(v.ProviderObjectUID), derefOr(v.AlertRuleUID))
	name := topologyFirstNonBlank(derefOr(v.RuleName), derefOr(v.Title))
	if providerUID == "" {
		// The Mimir/Prometheus ruler shape: qualify the rule name with its
		// namespace/file/group anchors through the shared injective encoder so
		// graph provider_uid matches observability_assets_current.provider_object_uid
		// verbatim even when anchors contain "/" or "%".
		providerUID = obsassets.RuleFallbackUID(derefOr(v.Namespace), derefOr(v.File), topologyFirstNonBlank(derefOr(v.GroupName), derefOr(v.RuleGroup)), name)
	}
	if name == "" || strings.Trim(providerUID, "/") == "" {
		tally.skipped++
		return nil
	}
	uid := observabilityNodeUID(topologyLabelAlertRule, v.SourceInstanceID, providerUID)
	cluster := topologyLabelValueAliased(v.Labels, nil, v.ReferencedLabels, "cluster")
	namespace := topologyLabelValueAliased(v.Labels, nil, v.ReferencedLabels, "namespace")
	service := topologyLabelValueAliased(v.Labels, []string{derefOr(v.ServiceRef)}, v.ReferencedLabels, "service", "app", "service_name")
	// The raw annotation never reaches the graph: only the sanitized form
	// (scheme/host/path) is stored, so embedded credentials or query
	// tokens cannot leak into a Neo4j property.
	runbook := sanitizedRunbookURL(v.Annotations["runbook_url"])
	row := map[string]any{
		"label": topologyLabelAlertRule, "uid": uid,
		"name": name, "title": derefOr(v.Title),
		"rule_group": topologyFirstNonBlank(derefOr(v.GroupName), derefOr(v.RuleGroup)),
		"severity":   v.Labels["severity"], "state": derefOr(v.State),
		"provider":           topologyFirstNonBlank(derefOr(v.Provider), derefOr(v.BackendKind), "grafana"),
		"source_instance_id": strings.TrimSpace(v.SourceInstanceID), "provider_uid": providerUID,
		"sanitized_url": derefOr(v.SanitizedURL), "runbook_url": runbook,
		"cluster": cluster, "namespace": namespace, "service_name": service,
		"source_fact_id": env.FactID,
	}
	if !acc.add(row, tally) {
		return nil
	}
	for _, datasourceUID := range v.DatasourceUIDs {
		addDatasourceEdge(edges, topologyLabelAlertRule, uid, v.SourceInstanceID, datasourceUID)
	}
	addWorkloadBridges(edges, "MONITORS_WORKLOAD", topologyLabelAlertRule, uid, cluster, namespace, service)
	addNamespaceBridge(edges, "OBSERVES_NAMESPACE", topologyLabelAlertRule, uid, cluster, namespace)
	if repoURL := runbookRepositoryURL(v.Annotations["runbook_url"]); repoURL != "" {
		*edges = append(*edges, map[string]any{
			"relationship_type": "DOCUMENTED_IN",
			"source_label":      topologyLabelAlertRule,
			"target_label":      "Repository",
			"source_uid":        uid,
			"target_key":        repoURL,
			"resolution_method": "exact_runbook_repository_url",
		})
	}
	return nil
}

// extractTopologyLogSignal handles one observed_log_signal fact: a
// LokiLogStream node plus LOGS_FOR bridges from its allowlisted stream
// labels. Stream label values are structural identifiers only; no log body
// exists on this fact kind.
func extractTopologyLogSignal(env facts.Envelope, acc *topologyNodeAccumulator, edges *[]map[string]any, tally *observabilityTopologyTally) error {
	v, err := schemadecode.DecodeObservabilityObservedLogSignal(env)
	if err != nil {
		return err
	}
	providerUID := strings.TrimSpace(v.ProviderObjectUID)
	if providerUID == "" {
		tally.skipped++
		return nil
	}
	cluster := topologyLabelValueAliased(v.StreamLabels, nil, v.DiscoveredLabelValues, "cluster")
	namespace := topologyLabelValueAliased(v.StreamLabels, nil, v.DiscoveredLabelValues, "namespace")
	service := topologyLabelValueAliased(v.StreamLabels, []string{derefOr(v.AppName)}, v.DiscoveredLabelValues, "service", "app", "service_name")
	uid := observabilityNodeUID(topologyLabelLokiLogStream, v.SourceInstanceID, providerUID)
	if !acc.add(map[string]any{
		"label": topologyLabelLokiLogStream, "uid": uid,
		"name":               topologyFirstNonBlank(service, providerUID),
		"provider":           topologyFirstNonBlank(derefOr(v.Provider), "loki"),
		"source_instance_id": strings.TrimSpace(v.SourceInstanceID), "provider_uid": providerUID,
		"cluster": cluster, "namespace": namespace, "service_name": service, "app": v.StreamLabels["app"],
		"source_fact_id": env.FactID,
	}, tally) {
		return nil
	}
	addWorkloadBridges(edges, "LOGS_FOR", topologyLabelLokiLogStream, uid, cluster, namespace, service)
	return nil
}

// tempoServiceIdentity is the TempoService provider identity segment:
// namespace-qualified service name inside one source instance. Cluster is a
// property, not identity, because service-graph facts carry no cluster.
func tempoServiceIdentity(namespace, service string) string {
	return strings.TrimSpace(namespace) + "/" + strings.TrimSpace(service)
}

// tempoServiceNodeRow builds one TempoService node row. providerUID carries the
// observed_trace_signal provider_object_uid when known (matching
// observability_assets_current.provider_object_uid); service_graph_edge calls
// pass "" so acc.add merges both facts on the shared uid without conflict.
func tempoServiceNodeRow(env facts.Envelope, sourceInstanceID, namespace, service, cluster, environment, providerUID string) (string, map[string]any) {
	identity := tempoServiceIdentity(namespace, service)
	uid := observabilityNodeUID(topologyLabelTempoService, sourceInstanceID, identity)
	return uid, map[string]any{
		"label": topologyLabelTempoService, "uid": uid,
		"name": strings.TrimSpace(service), "service_name": strings.TrimSpace(service),
		"provider":           "tempo",
		"source_instance_id": strings.TrimSpace(sourceInstanceID), "provider_uid": strings.TrimSpace(providerUID),
		"cluster": cluster, "namespace": strings.TrimSpace(namespace), "environment": environment,
		"source_fact_id": env.FactID,
	}
}

// extractTopologyTraceSignal handles one observed_trace_signal fact: a
// TempoService node for the exact OTEL service.name, plus TRACES_WORKLOAD
// bridges keyed on the k8s deployment/namespace/cluster resource tags.
func extractTopologyTraceSignal(env facts.Envelope, acc *topologyNodeAccumulator, edges *[]map[string]any, tally *observabilityTopologyTally) error {
	v, err := schemadecode.DecodeObservabilityObservedTraceSignal(env)
	if err != nil {
		return err
	}
	service := topologyLabelValueAliased(v.ResourceTags, []string{derefOr(v.ServiceName)}, v.DiscoveredTagValues, "service.name")
	if service == "" {
		tally.skipped++
		return nil
	}
	namespace := topologyLabelValueAliased(v.ResourceTags, []string{derefOr(v.K8sNamespaceName), derefOr(v.ServiceNamespace)}, v.DiscoveredTagValues, "k8s.namespace.name", "service.namespace")
	cluster := topologyLabelValueAliased(v.ResourceTags, []string{derefOr(v.K8sClusterName)}, v.DiscoveredTagValues, "k8s.cluster.name")
	providerUID := topologyFirstNonBlank(strings.TrimSpace(v.ProviderObjectUID), tempoServiceIdentity(namespace, service))
	uid, row := tempoServiceNodeRow(env, v.SourceInstanceID, namespace, service, cluster, derefOr(v.DeploymentEnvironment), providerUID)
	if !acc.add(row, tally) {
		return nil
	}
	deploymentName := topologyLabelValueAliased(v.ResourceTags, []string{derefOr(v.K8sDeploymentName)}, v.DiscoveredTagValues, "k8s.deployment.name")
	workloadName := deploymentName
	if workloadName == "" && strings.TrimSpace(derefOr(v.K8sDeploymentName)) == "" && strings.TrimSpace(v.ResourceTags["k8s.deployment.name"]) == "" {
		workloadName = service
	}
	addWorkloadBridges(edges, "TRACES_WORKLOAD", topologyLabelTempoService, uid, cluster, namespace, workloadName)
	return nil
}

// extractTopologyServiceGraph handles one service_graph_edge fact: both
// endpoint TempoService nodes plus the OBSERVED_CALLS edge between them.
// The fact is itself runtime evidence that both services were observed, so
// endpoint nodes from it are observed truth, not fabrication.
func extractTopologyServiceGraph(env facts.Envelope, acc *topologyNodeAccumulator, edges *[]map[string]any, tally *observabilityTopologyTally) error {
	v, err := schemadecode.DecodeObservabilityServiceGraphEdge(env)
	if err != nil {
		return err
	}
	client := strings.TrimSpace(v.ClientService)
	server := strings.TrimSpace(v.ServerService)
	if client == "" || server == "" {
		tally.skipped++
		return nil
	}
	clientUID, clientRow := tempoServiceNodeRow(env, v.SourceInstanceID, derefOr(v.ClientNamespace), client, "", "", "")
	serverUID, serverRow := tempoServiceNodeRow(env, v.SourceInstanceID, derefOr(v.ServerNamespace), server, "", "", "")
	clientOK := acc.add(clientRow, tally)
	serverOK := acc.add(serverRow, tally)
	if !clientOK || !serverOK {
		return nil
	}
	*edges = append(*edges, map[string]any{
		"relationship_type": "OBSERVED_CALLS",
		"source_label":      topologyLabelTempoService,
		"target_label":      topologyLabelTempoService,
		"source_uid":        clientUID,
		"target_key":        serverUID,
		"resolution_method": "exact_service_graph_endpoints",
	})
	return nil
}
