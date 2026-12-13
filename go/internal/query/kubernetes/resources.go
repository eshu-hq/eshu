// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// resourceMaxLimit bounds every live Kubernetes resource page and summary.
	resourceMaxLimit = 200
	// resourceSummaryMaxOffset bounds offset continuation on grouped counts.
	resourceSummaryMaxOffset = 10000
	// resourceQueryMinRunes is the shortest q substring the trigram index can
	// serve selectively; shorter input would walk the whole index.
	resourceQueryMinRunes = 3
	// resourceFilterMaxBytes bounds any single filter value.
	resourceFilterMaxBytes = 512
	// RepoBindingMaxObjects bounds the graph-resolved live objects a repo_id
	// filter binds; more than this is reported as a truncated binding.
	RepoBindingMaxObjects = 500
)

// errInvalidResourceFilter marks a caller-side filter error that maps to 400.
var errInvalidResourceFilter = errors.New("invalid kubernetes resource filter")

// LiveObjectStore reads the kubernetes_live_objects_current read model
// (#12230) for the fleet Kubernetes resource list, summary, and topology
// anchor reads (#12232). It writes nothing.
//
// The name avoids the bare "...CorrelationStore" suffix on purpose; see the
// package README gotcha about the route-serves-data registry.
type LiveObjectStore interface {
	ListLiveObjects(context.Context, ResourceFilter) ([]ResourceRow, error)
	SummarizeLiveObjects(context.Context, ResourceSummaryFilter) (ResourceSummary, error)
	LookupLiveObjects(context.Context, LiveObjectLookup) ([]ResourceRow, error)
}

// ObjectKey is one (cluster_id, object_id) primary key of a live object.
type ObjectKey struct {
	ClusterID string
	ObjectID  string
}

// ResourceGrant carries the access-scoping bound for live object reads. Rows
// are visible when AllScopes is true, or when scope_id is in
// AllowedRepositoryIDs or AllowedScopeIDs.
type ResourceGrant struct {
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// empty reports a scoped caller with no grants; such a read returns no rows
// without a query.
func (g ResourceGrant) empty() bool {
	return !g.AllScopes && len(g.AllowedRepositoryIDs) == 0 && len(g.AllowedScopeIDs) == 0
}

// ResourceMatch is the filter set shared by the list and summary reads. Every
// non-empty field adds one fixed, parameter-bound SQL fragment.
type ResourceMatch struct {
	ClusterID      string
	Namespace      string
	Kind           string
	Query          string
	LabelKey       string
	LabelValue     string
	HasLabel       bool
	ImageRef       string
	ServiceAccount string
	NodeName       string
	WorkloadID     string
	Environment    string
	// RepoID binds rows whose owning_repo_id equals it, or whose key is in
	// RepoObjectKeys (resolved from the graph GitOps bridge by the handler).
	RepoID         string
	RepoObjectKeys []ObjectKey
}

// ResourceFilter bounds one live resource list page.
type ResourceFilter struct {
	Match ResourceMatch
	Grant ResourceGrant
	// After is the exclusive keyset position; nil starts from the beginning.
	After *ResourceKeyset
	// Limit is the row budget sent to SQL (the handler asks for limit+1).
	Limit int
}

// ResourceKeyset is the browse-index keyset position.
type ResourceKeyset struct {
	ClusterID string
	Namespace string
	Kind      string
	Name      string
	ObjectID  string
}

// ResourceRow is one kubernetes_live_objects_current row as the list,
// topology, and enrichment surfaces return it.
type ResourceRow struct {
	ObjectID        string            `json:"object_id"`
	ClusterID       string            `json:"cluster_id"`
	Namespace       string            `json:"namespace"`
	Kind            string            `json:"kind"`
	APIVersion      string            `json:"api_version"`
	Name            string            `json:"name"`
	Labels          map[string]string `json:"labels"`
	DesiredReplicas *int32            `json:"desired_replicas"`
	ReadyReplicas   *int32            `json:"ready_replicas"`
	PodPhase        string            `json:"pod_phase"`
	Images          []string          `json:"images"`
	ServiceAccount  string            `json:"service_account"`
	NodeName        string            `json:"node_name"`
	Hostnames       []string          `json:"hostnames"`
	LBHostnames     []string          `json:"lb_hostnames"`
	OwningRepoID    string            `json:"owning_repo_id"`
	WorkloadID      string            `json:"workload_id"`
	ArgoCDApp       string            `json:"argocd_app"`
	ObservedAt      time.Time         `json:"observed_at"`
	// ScopeID is the row's ingestion scope; it is used for grant checks and
	// never serialized.
	ScopeID string `json:"-"`
}

// keyset returns the row's browse keyset position.
func (r ResourceRow) keyset() ResourceKeyset {
	return ResourceKeyset{
		ClusterID: r.ClusterID, Namespace: r.Namespace, Kind: r.Kind,
		Name: r.Name, ObjectID: r.ObjectID,
	}
}

// ResourceGroupBy is the closed summary grouping vocabulary.
type ResourceGroupBy string

// Summary grouping dimensions.
const (
	GroupByCluster          ResourceGroupBy = "cluster"
	GroupByNamespace        ResourceGroupBy = "namespace"
	GroupByKind             ResourceGroupBy = "kind"
	GroupByEnvironment      ResourceGroupBy = "environment"
	GroupByNodeInstanceType ResourceGroupBy = "node_instance_type"
)

// ResourceSummaryFilter bounds one grouped live resource count.
type ResourceSummaryFilter struct {
	Match   ResourceMatch
	Grant   ResourceGrant
	GroupBy ResourceGroupBy
	// Limit is the bucket budget sent to SQL (the handler asks for limit+1).
	Limit int
	// Offset is the zero-based bucket offset sent to SQL.
	Offset int
}

// ResourceSummaryBucket is one grouped count. Value "" is the unbound bucket
// (for example a namespace with no environment binding).
type ResourceSummaryBucket struct {
	Value              string    `json:"value"`
	Count              int64     `json:"count"`
	LatestObservedAt   time.Time `json:"latest_observed_at"`
	EarliestObservedAt time.Time `json:"earliest_observed_at"`
}

// ResourceSummary is the grouped count result plus totals over every bucket
// the filter matched, including buckets beyond the page.
type ResourceSummary struct {
	Buckets       []ResourceSummaryBucket
	TotalBuckets  int64
	TotalObjects  int64
	MaxObservedAt time.Time
}

// LiveObjectLookup reads live rows by exact identity, for the topology anchor
// and the cross-domain enrichments. ObjectID with an optional ClusterID, or
// Keys, is required; Limit bounds the rows.
type LiveObjectLookup struct {
	ObjectID  string
	ClusterID string
	Keys      []ObjectKey
	Grant     ResourceGrant
	Limit     int
}

// parseLabelSelector parses one strict "key=value" label filter. The key must
// be non-empty, the value may be empty, and exactly one '=' separates them.
func parseLabelSelector(raw string) (key, value string, err error) {
	if strings.Count(raw, "=") != 1 {
		return "", "", fmt.Errorf("%w: label must be key=value", errInvalidResourceFilter)
	}
	key, value, _ = strings.Cut(raw, "=")
	if strings.TrimSpace(key) != key || key == "" {
		return "", "", fmt.Errorf("%w: label key must be non-empty without surrounding spaces", errInvalidResourceFilter)
	}
	return key, value, nil
}

// validateResourceQuery checks the q substring bound.
func validateResourceQuery(q string) error {
	if q == "" {
		return nil
	}
	if n := utf8.RuneCountInString(q); n < resourceQueryMinRunes {
		return fmt.Errorf("%w: q must be at least %d characters", errInvalidResourceFilter, resourceQueryMinRunes)
	}
	return nil
}

// validateFilterValues rejects oversized filter values.
func (m ResourceMatch) validate() error {
	for name, value := range map[string]string{
		"cluster_id": m.ClusterID, "namespace": m.Namespace, "kind": m.Kind,
		"q": m.Query, "label": m.LabelKey + m.LabelValue, "image_ref": m.ImageRef,
		"service_account": m.ServiceAccount, "node_name": m.NodeName,
		"workload_id": m.WorkloadID, "environment": m.Environment, "repo_id": m.RepoID,
	} {
		if len(value) > resourceFilterMaxBytes {
			return fmt.Errorf("%w: %s exceeds %d bytes", errInvalidResourceFilter, name, resourceFilterMaxBytes)
		}
	}
	return validateResourceQuery(m.Query)
}

// escapeLikePattern escapes LIKE metacharacters so q is a literal substring.
func escapeLikePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(q)
}
