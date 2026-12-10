// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// AssetBinding is the bounded set of (scope_id, asset_id) keys resolved from
// Neo4j #12236 observability topology edges for one workload, repository,
// PagerDuty service, namespace, or incident anchor.
type AssetBinding struct {
	Keys      []AssetKey
	Truncated bool
	// NotGranted reports that the caller's grant excludes the requested anchor
	// (or carries no grants at all), so nothing was read from Neo4j.
	NotGranted bool
}

// ObservedCall is one runtime service-to-service call materialized by an
// OBSERVED_CALLS edge between TempoService nodes (#12236).
type ObservedCall struct {
	Direction        string `json:"direction"`
	SourceService    string `json:"source_service"`
	SourceNamespace  string `json:"source_namespace,omitempty"`
	TargetService    string `json:"target_service"`
	TargetNamespace  string `json:"target_namespace,omitempty"`
	SourceInstanceID string `json:"source_instance_id,omitempty"`
}

// ObservedCallResult holds bounded OBSERVED_CALLS edges for one anchor.
type ObservedCallResult struct {
	Calls      []ObservedCall
	Truncated  bool
	NotGranted bool
}

// AssetBinder resolves bounded observability asset keys and runtime
// OBSERVED_CALLS edges from the canonical Neo4j graph (#12236).
type AssetBinder interface {
	BindWorkloadAssets(ctx context.Context, workloadID string, grant AssetGrant, kinds []string, limit int) (AssetBinding, error)
	BindRepoAssets(ctx context.Context, repoID string, grant AssetGrant, kinds []string, limit int) (AssetBinding, error)
	BindPagerDutyServiceAssets(ctx context.Context, pagerdutyServiceID string, grant AssetGrant, kinds []string, limit int) (AssetBinding, error)
	BindNamespaceAssets(ctx context.Context, namespaceUID string, grant AssetGrant, kinds []string, limit int) (AssetBinding, error)
	BindIncidentAssets(ctx context.Context, pagerdutyServiceID, incidentID string, grant AssetGrant, limit int) (AssetBinding, error)
	BindIncidentUIDAssets(ctx context.Context, incidentUID string, grant AssetGrant, limit int) (AssetBinding, error)
	ListWorkloadObservedCalls(ctx context.Context, workloadID string, grant AssetGrant, limit int) (ObservedCallResult, error)
	ListRepoObservedCalls(ctx context.Context, repoID string, grant AssetGrant, limit int) (ObservedCallResult, error)
	ListPagerDutyServiceObservedCalls(ctx context.Context, pagerdutyServiceID string, grant AssetGrant, limit int) (ObservedCallResult, error)
	ListTempoServiceObservedCalls(ctx context.Context, tempoServiceUID string, grant AssetGrant, limit int) (ObservedCallResult, error)
}

// GraphAssetBinder implements AssetBinder over querycontract.GraphQuery using
// the #12236 observability and PagerDuty topology vocabulary.
type GraphAssetBinder struct {
	Graph querycontract.GraphQuery
}

// NewGraphAssetBinder returns an AssetBinder over graph, or nil when graph is
// nil so handlers report 503 and enrichers report unavailable without failing
// parent responses.
func NewGraphAssetBinder(graph querycontract.GraphQuery) AssetBinder {
	if graph == nil {
		return nil
	}
	return GraphAssetBinder{Graph: graph}
}

func filterBindingStmts(stmts []bindingStmt, kinds []string) []bindingStmt {
	if len(kinds) == 0 {
		return stmts
	}
	out := make([]bindingStmt, 0, len(stmts))
	for _, s := range stmts {
		if slices.Contains(kinds, s.assetKind) {
			out = append(out, s)
		}
	}
	return out
}

// pagerdutyServiceNodeUID mirrors reducer/incident.pagerdutyNodeUID so callers
// can pass either the raw PagerDuty provider ID or the graph node uid.
func pagerdutyServiceNodeUID(serviceID string) string {
	sum := sha256.Sum256([]byte("PagerDutyService|pagerduty|" + strings.TrimSpace(serviceID)))
	return hex.EncodeToString(sum[:])
}

func pagerdutyServiceUIDs(serviceID string) []string {
	serviceID = strings.TrimSpace(serviceID)
	if serviceID == "" {
		return []string{}
	}
	return cleanIDs([]string{pagerdutyServiceNodeUID(serviceID), serviceID})
}

func pagerdutyIncidentNodeUID(incidentID string) string {
	sum := sha256.Sum256([]byte("Incident|pagerduty|" + strings.TrimSpace(incidentID)))
	return hex.EncodeToString(sum[:])
}

func pagerdutyIncidentUIDs(incidentID string) []string {
	incidentID = strings.TrimSpace(incidentID)
	if incidentID == "" {
		return []string{}
	}
	return cleanIDs([]string{pagerdutyIncidentNodeUID(incidentID), incidentID})
}

// BindWorkloadAssets resolves bounded (scope_id, asset_id) keys attached to
// workloadID through OBSERVES_WORKLOAD, MONITORS_WORKLOAD, LOGS_FOR, and
// TRACES_WORKLOAD edges.
func (g GraphAssetBinder) BindWorkloadAssets(ctx context.Context, workloadID string, grant AssetGrant, kinds []string, limit int) (AssetBinding, error) {
	if g.Graph == nil {
		return AssetBinding{}, errGraphBinderUnconfigured
	}
	if grant.Empty() {
		return AssetBinding{NotGranted: true}, nil
	}
	stmts := filterBindingStmts(workloadBindingStmts, kinds)
	if len(stmts) == 0 {
		return AssetBinding{Keys: []AssetKey{}}, nil
	}
	return g.bind(ctx, stmts, grant.graphParams(map[string]any{"workload_id": workloadID}), limit, "bind workload observability assets")
}

// BindRepoAssets resolves bounded (scope_id, asset_id) keys attached to repoID
// through DOCUMENTED_IN, OWNED_BY_REPO + PAGES_SERVICE, and repository
// workloads. A grant that excludes repoID reads nothing and returns NotGranted.
func (g GraphAssetBinder) BindRepoAssets(ctx context.Context, repoID string, grant AssetGrant, kinds []string, limit int) (AssetBinding, error) {
	if g.Graph == nil {
		return AssetBinding{}, errGraphBinderUnconfigured
	}
	if grant.Empty() || !grant.allowsID(repoID) {
		return AssetBinding{NotGranted: true}, nil
	}
	stmts := filterBindingStmts(repoBindingStmts, kinds)
	if len(stmts) == 0 {
		return AssetBinding{Keys: []AssetKey{}}, nil
	}
	return g.bind(ctx, stmts, grant.graphParams(map[string]any{"repo_id": repoID}), limit, "bind repository observability assets")
}

// BindPagerDutyServiceAssets resolves bounded (scope_id, asset_id) keys for
// alert rules paging pagerdutyServiceID through PAGES_SERVICE.
func (g GraphAssetBinder) BindPagerDutyServiceAssets(ctx context.Context, pagerdutyServiceID string, grant AssetGrant, kinds []string, limit int) (AssetBinding, error) {
	if g.Graph == nil {
		return AssetBinding{}, errGraphBinderUnconfigured
	}
	if grant.Empty() {
		return AssetBinding{NotGranted: true}, nil
	}
	stmts := filterBindingStmts(pagerDutyServiceBindingStmts, kinds)
	if len(stmts) == 0 {
		return AssetBinding{Keys: []AssetKey{}}, nil
	}
	return g.bind(ctx, stmts, grant.graphParams(map[string]any{"service_uids": pagerdutyServiceUIDs(pagerdutyServiceID)}), limit, "bind pagerduty service observability assets")
}

// BindNamespaceAssets resolves bounded (scope_id, asset_id) keys attached to a
// KubernetesNamespace node through OBSERVES_NAMESPACE.
func (g GraphAssetBinder) BindNamespaceAssets(ctx context.Context, namespaceUID string, grant AssetGrant, kinds []string, limit int) (AssetBinding, error) {
	if g.Graph == nil {
		return AssetBinding{}, errGraphBinderUnconfigured
	}
	if grant.Empty() {
		return AssetBinding{NotGranted: true}, nil
	}
	stmts := filterBindingStmts(namespaceBindingStmts, kinds)
	if len(stmts) == 0 {
		return AssetBinding{Keys: []AssetKey{}}, nil
	}
	return g.bind(ctx, stmts, grant.graphParams(map[string]any{"uid": namespaceUID}), limit, "bind namespace observability assets")
}

// BindIncidentAssets resolves bounded (scope_id, asset_id) keys for an
// incident's PagerDuty service (PAGES_SERVICE and SUPPORTS_WORKLOAD
// dashboards/rules) and incident node (TRIGGERED_BY_RULE anchored on
// Incident.uid).
func (g GraphAssetBinder) BindIncidentAssets(ctx context.Context, pagerdutyServiceID, incidentID string, grant AssetGrant, limit int) (AssetBinding, error) {
	if g.Graph == nil {
		return AssetBinding{}, errGraphBinderUnconfigured
	}
	if grant.Empty() {
		return AssetBinding{NotGranted: true}, nil
	}
	var stmts []bindingStmt
	params := grant.graphParams(map[string]any{})
	if strings.TrimSpace(pagerdutyServiceID) != "" {
		params["service_uids"] = pagerdutyServiceUIDs(pagerdutyServiceID)
		stmts = append(stmts, pagerDutyServiceBindingStmts...)
		stmts = append(stmts, pagerDutyIncidentWorkloadStmts...)
	}
	if strings.TrimSpace(incidentID) != "" {
		params["incident_uids"] = pagerdutyIncidentUIDs(incidentID)
		stmts = append(stmts, incidentTriggerRuleStmts...)
	}
	if len(stmts) == 0 {
		return AssetBinding{Keys: []AssetKey{}}, nil
	}
	return g.bind(ctx, stmts, params, limit, "bind incident observability assets")
}

// BindIncidentUIDAssets resolves bounded (scope_id, asset_id) keys anchored on
// an Incident node uid via TRIGGERED_BY_RULE and AFFECTS_SERVICE.
func (g GraphAssetBinder) BindIncidentUIDAssets(ctx context.Context, incidentUID string, grant AssetGrant, limit int) (AssetBinding, error) {
	if g.Graph == nil {
		return AssetBinding{}, errGraphBinderUnconfigured
	}
	if grant.Empty() {
		return AssetBinding{NotGranted: true}, nil
	}
	return g.bind(ctx, incidentUIDStmts, grant.graphParams(map[string]any{"uid": incidentUID}), limit, "bind incident uid observability assets")
}

// ListWorkloadObservedCalls reads bounded OBSERVED_CALLS edges touching
// TempoService nodes that trace workloadID.
func (g GraphAssetBinder) ListWorkloadObservedCalls(ctx context.Context, workloadID string, grant AssetGrant, limit int) (ObservedCallResult, error) {
	if g.Graph == nil {
		return ObservedCallResult{}, errGraphBinderUnconfigured
	}
	if grant.Empty() {
		return ObservedCallResult{Calls: []ObservedCall{}, NotGranted: true}, nil
	}
	return g.queryObservedCalls(ctx, workloadObservedCallStmts, grant.graphParams(map[string]any{"workload_id": workloadID}), limit, "list workload observed calls")
}

// ListRepoObservedCalls reads bounded OBSERVED_CALLS edges touching
// TempoService nodes that trace repoID's workloads.
func (g GraphAssetBinder) ListRepoObservedCalls(ctx context.Context, repoID string, grant AssetGrant, limit int) (ObservedCallResult, error) {
	if g.Graph == nil {
		return ObservedCallResult{}, errGraphBinderUnconfigured
	}
	if grant.Empty() || !grant.allowsID(repoID) {
		return ObservedCallResult{Calls: []ObservedCall{}, NotGranted: true}, nil
	}
	return g.queryObservedCalls(ctx, repoObservedCallStmts, grant.graphParams(map[string]any{"repo_id": repoID}), limit, "list repository observed calls")
}

// ListPagerDutyServiceObservedCalls reads bounded OBSERVED_CALLS edges for
// workloads supported by pagerdutyServiceID.
func (g GraphAssetBinder) ListPagerDutyServiceObservedCalls(ctx context.Context, pagerdutyServiceID string, grant AssetGrant, limit int) (ObservedCallResult, error) {
	if g.Graph == nil {
		return ObservedCallResult{}, errGraphBinderUnconfigured
	}
	if grant.Empty() {
		return ObservedCallResult{Calls: []ObservedCall{}, NotGranted: true}, nil
	}
	if strings.TrimSpace(pagerdutyServiceID) == "" {
		return ObservedCallResult{Calls: []ObservedCall{}}, nil
	}
	return g.queryObservedCalls(ctx, pagerDutyObservedCallStmts, grant.graphParams(map[string]any{"service_uids": pagerdutyServiceUIDs(pagerdutyServiceID)}), limit, "list pagerduty service observed calls")
}

// ListTempoServiceObservedCalls reads bounded OBSERVED_CALLS edges anchored on
// one TempoService node uid.
func (g GraphAssetBinder) ListTempoServiceObservedCalls(ctx context.Context, tempoServiceUID string, grant AssetGrant, limit int) (ObservedCallResult, error) {
	if g.Graph == nil {
		return ObservedCallResult{}, errGraphBinderUnconfigured
	}
	if grant.Empty() {
		return ObservedCallResult{Calls: []ObservedCall{}, NotGranted: true}, nil
	}
	return g.queryObservedCalls(ctx, tempoServiceObservedCallStmts, grant.graphParams(map[string]any{"uid": tempoServiceUID}), limit, "list tempo service observed calls")
}

func (g GraphAssetBinder) bind(ctx context.Context, stmts []bindingStmt, params map[string]any, limit int, op string) (AssetBinding, error) {
	if limit <= 0 {
		limit = GraphBindingMaxAssets
	}
	params["limit"] = limit + 1
	seen := map[AssetKey]struct{}{}
	keys := make([]AssetKey, 0)
	truncated := false
	for _, stmt := range stmts {
		rows, err := g.Graph.Run(ctx, stmt.cypher, params)
		if err != nil {
			return AssetBinding{}, fmt.Errorf("%s: %w", op, err)
		}
		if len(rows) > limit {
			truncated = true
		}
		for _, row := range rows {
			scopeID := strings.TrimSpace(strVal(row["scope_id"]))
			sourceInstanceID := strings.TrimSpace(strVal(row["source_instance_id"]))
			providerUID := strings.TrimSpace(strVal(row["provider_uid"]))
			if scopeID == "" || providerUID == "" {
				continue
			}
			primary := AssetKey{ScopeID: scopeID, AssetID: FormatAssetID(stmt.assetKind, sourceInstanceID, providerUID)}
			if _, dup := seen[primary]; !dup {
				seen[primary] = struct{}{}
				keys = append(keys, primary)
			}
			// TempoService nodes set provider_uid to "namespace/service", while
			// observed_trace_signal asset rows may key on bare service_name
			// when provider_object_uid was absent on the fact.
			if stmt.assetKind == AssetKindTracedService {
				if svc := strings.TrimSpace(strVal(row["service_name"])); svc != "" && svc != providerUID {
					alt := AssetKey{ScopeID: scopeID, AssetID: FormatAssetID(stmt.assetKind, sourceInstanceID, svc)}
					if _, dup := seen[alt]; !dup {
						seen[alt] = struct{}{}
						keys = append(keys, alt)
					}
				}
			}
		}
	}
	sortAssetKeys(keys)
	if len(keys) > limit {
		keys = keys[:limit]
		truncated = true
	}
	return AssetBinding{Keys: keys, Truncated: truncated}, nil
}

func (g GraphAssetBinder) queryObservedCalls(ctx context.Context, stmts []observedCallStmt, params map[string]any, limit int, op string) (ObservedCallResult, error) {
	if limit <= 0 {
		limit = EnrichmentMaxObservedCalls
	}
	params["limit"] = limit + 1
	seen := map[ObservedCall]struct{}{}
	calls := make([]ObservedCall, 0)
	truncated := false
	for _, stmt := range stmts {
		rows, err := g.Graph.Run(ctx, stmt.cypher, params)
		if err != nil {
			return ObservedCallResult{}, fmt.Errorf("%s: %w", op, err)
		}
		if len(rows) > limit {
			truncated = true
		}
		for _, row := range rows {
			call := ObservedCall{
				Direction:        stmt.direction,
				SourceService:    strings.TrimSpace(strVal(row["source_service"])),
				SourceNamespace:  strings.TrimSpace(strVal(row["source_namespace"])),
				TargetService:    strings.TrimSpace(strVal(row["target_service"])),
				TargetNamespace:  strings.TrimSpace(strVal(row["target_namespace"])),
				SourceInstanceID: strings.TrimSpace(strVal(row["source_instance_id"])),
			}
			if call.SourceService == "" || call.TargetService == "" {
				continue
			}
			if _, dup := seen[call]; dup {
				continue
			}
			seen[call] = struct{}{}
			calls = append(calls, call)
		}
	}
	sort.Slice(calls, func(i, j int) bool {
		if calls[i].Direction != calls[j].Direction {
			return calls[i].Direction < calls[j].Direction
		}
		if calls[i].SourceService != calls[j].SourceService {
			return calls[i].SourceService < calls[j].SourceService
		}
		if calls[i].TargetService != calls[j].TargetService {
			return calls[i].TargetService < calls[j].TargetService
		}
		if calls[i].SourceNamespace != calls[j].SourceNamespace {
			return calls[i].SourceNamespace < calls[j].SourceNamespace
		}
		if calls[i].TargetNamespace != calls[j].TargetNamespace {
			return calls[i].TargetNamespace < calls[j].TargetNamespace
		}
		return calls[i].SourceInstanceID < calls[j].SourceInstanceID
	})
	if len(calls) > limit {
		calls = calls[:limit]
		truncated = true
	}
	return ObservedCallResult{Calls: calls, Truncated: truncated}, nil
}

func sortAssetKeys(keys []AssetKey) {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].ScopeID != keys[j].ScopeID {
			return keys[i].ScopeID < keys[j].ScopeID
		}
		return keys[i].AssetID < keys[j].AssetID
	})
}

func intersectAssetKeys(a, b []AssetKey) []AssetKey {
	if len(a) == 0 || len(b) == 0 {
		return []AssetKey{}
	}
	setB := make(map[AssetKey]struct{}, len(b))
	for _, k := range b {
		setB[k] = struct{}{}
	}
	out := make([]AssetKey, 0, min(len(a), len(b)))
	for _, k := range a {
		if _, ok := setB[k]; ok {
			out = append(out, k)
		}
	}
	sortAssetKeys(out)
	return out
}

func strVal(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}
