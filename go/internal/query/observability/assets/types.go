// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// DefaultLimit is the default page size when limit is omitted.
	DefaultLimit = 50
	// MaxLimit is the maximum page size accepted on list endpoints.
	MaxLimit = 200
	// QueryMinRunes is the shortest q substring the trigram indexes can
	// serve selectively.
	QueryMinRunes = 3
	// FilterMaxBytes bounds any single filter value.
	FilterMaxBytes = 512
	// GraphBindingMaxAssets bounds the graph-resolved (scope_id, asset_id)
	// keys a workload_id, repo_id, or pagerduty_service_id filter binds.
	GraphBindingMaxAssets = 500
)

// AssetKind values stored in observability_assets_current.asset_kind (#12235).
const (
	AssetKindDashboard        = "dashboard"
	AssetKindAlertRule        = "alert_rule"
	AssetKindRecordingRule    = "recording_rule"
	AssetKindActiveAlert      = "active_alert"
	AssetKindLogStream        = "log_stream"
	AssetKindTracedService    = "traced_service"
	AssetKindServiceGraphEdge = "service_graph_edge"
	AssetKindScrapeTarget     = "scrape_target"
)

// Endpoint asset_kind families served by the three fleet read routes.
var (
	DashboardAssetKinds = []string{AssetKindDashboard}
	RuleAssetKinds      = []string{AssetKindAlertRule, AssetKindRecordingRule, AssetKindActiveAlert}
	SignalAssetKinds    = []string{AssetKindLogStream, AssetKindTracedService, AssetKindServiceGraphEdge, AssetKindScrapeTarget}
)

var (
	// errInvalidAssetFilter marks a caller-side filter error that maps to 400.
	errInvalidAssetFilter = errors.New("invalid observability asset filter")
	// errAssetStoreUnconfigured reports a store built without a reader.
	errAssetStoreUnconfigured = errors.New("observability asset database is required")
	// errGraphBinderUnconfigured reports a graph binder built without a graph.
	errGraphBinderUnconfigured = errors.New("observability graph binder is required")
)

// ObservabilityAssetStore reads observability_assets_current (#12235) for the
// fleet observability dashboard, rule, and signal endpoints and cross-domain
// enrichments (#12237). It writes nothing.
type ObservabilityAssetStore interface {
	ListAssets(context.Context, AssetFilter) ([]AssetRow, error)
	LookupAssets(context.Context, AssetLookup) ([]AssetRow, error)
}

// AssetKey is one (scope_id, asset_id) primary key of observability_assets_current.
type AssetKey struct {
	ScopeID string
	AssetID string
}

// FormatAssetID builds the canonical observability_assets_current.asset_id from
// (kind, sourceInstanceID, uid), matching reducer/obscoverage/assets.assetKey
// with percent-escaping of "%" and ":" so the encoding stays injective.
func FormatAssetID(kind, sourceInstanceID, uid string) string {
	escape := func(part string) string {
		part = strings.ReplaceAll(strings.TrimSpace(part), "%", "%25")
		return strings.ReplaceAll(part, ":", "%3A")
	}
	return fmt.Sprintf("%s:%s:%s", escape(kind), escape(sourceInstanceID), escape(uid))
}

// AssetGrant carries the access-scoping bound for observability asset reads.
// Rows are visible when AllScopes is true, or when scope_id is in
// AllowedRepositoryIDs or AllowedScopeIDs.
type AssetGrant struct {
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// Empty reports a scoped caller with no grants; such a read returns no rows
// without querying Postgres or Neo4j.
func (g AssetGrant) Empty() bool {
	return !g.AllScopes && len(g.AllowedRepositoryIDs) == 0 && len(g.AllowedScopeIDs) == 0
}

// GrantFromAccess maps the caller's repository access filter onto the
// observability asset scope grant. A scoped caller with no grants maps to an
// empty grant.
func GrantFromAccess(access querycontract.RepositoryAccessFilter) AssetGrant {
	if access.Empty() {
		return AssetGrant{}
	}
	return AssetGrant{
		AllScopes:            !access.Scoped(),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
	}
}

// allowsID reports whether id is in the grant union; an unscoped grant allows
// every id.
func (g AssetGrant) allowsID(id string) bool {
	if g.AllScopes {
		return true
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for _, ids := range [][]string{g.AllowedRepositoryIDs, g.AllowedScopeIDs} {
		for _, granted := range ids {
			if strings.TrimSpace(granted) == id {
				return true
			}
		}
	}
	return false
}

// graphParams merges the fail-closed grant parameters into params. Lists are
// never nil because `x IN null` evaluates to null rather than false in Cypher.
func (g AssetGrant) graphParams(params map[string]any) map[string]any {
	scopes := cleanIDs(g.AllowedScopeIDs)
	repos := cleanIDs(g.AllowedRepositoryIDs)
	params["all_scopes"] = g.AllScopes
	params["allowed_scope_ids"] = scopes
	params["allowed_repository_ids"] = repos
	params["grant_ids"] = cleanIDs(append(append([]string{}, scopes...), repos...))
	return params
}

// cleanIDs returns sorted, deduplicated non-empty trimmed ids, never nil.
func cleanIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if _, dup := seen[id]; id == "" || dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// AssetMatch is the filter set for fleet observability asset list reads.
type AssetMatch struct {
	AssetKinds         []string
	Query              string
	Provider           string
	State              string
	Severity           string
	Namespace          string
	ServiceName        string
	ScopeID            string
	AssetKind          string
	WorkloadID         string
	RepoID             string
	PagerDutyServiceID string
	// BoundKeys holds the graph-resolved (scope_id, asset_id) keys when
	// WorkloadID, RepoID, or PagerDutyServiceID is set.
	BoundKeys []AssetKey
	// HasBoundKeys marks that a graph-backed filter was requested. When true
	// and BoundKeys is empty, reads return an empty slice without scanning
	// Postgres.
	HasBoundKeys bool
}

// hasGraphFilter reports whether any graph-backed filter is set.
func (m AssetMatch) hasGraphFilter() bool {
	return m.WorkloadID != "" || m.RepoID != "" || m.PagerDutyServiceID != ""
}

// validate checks filter length bounds, q trigram floor, and optional
// asset_kind narrowing against allowedKinds.
func (m *AssetMatch) validate(allowedKinds []string) error {
	for name, value := range map[string]string{
		"q":                    m.Query,
		"provider":             m.Provider,
		"state":                m.State,
		"severity":             m.Severity,
		"namespace":            m.Namespace,
		"service_name":         m.ServiceName,
		"scope_id":             m.ScopeID,
		"asset_kind":           m.AssetKind,
		"workload_id":          m.WorkloadID,
		"repo_id":              m.RepoID,
		"pagerduty_service_id": m.PagerDutyServiceID,
	} {
		if len(value) > FilterMaxBytes {
			return fmt.Errorf("%w: %s exceeds %d bytes", errInvalidAssetFilter, name, FilterMaxBytes)
		}
	}
	if m.Query != "" && utf8.RuneCountInString(m.Query) < QueryMinRunes {
		return fmt.Errorf("%w: q must be at least %d characters", errInvalidAssetFilter, QueryMinRunes)
	}
	if m.AssetKind != "" {
		if !slices.Contains(allowedKinds, m.AssetKind) {
			return fmt.Errorf("%w: asset_kind %q is not supported on this endpoint (allowed: %s)",
				errInvalidAssetFilter, m.AssetKind, strings.Join(allowedKinds, ", "))
		}
		m.AssetKinds = []string{m.AssetKind}
	} else {
		m.AssetKinds = slices.Clone(allowedKinds)
	}
	return nil
}

// AssetKeyset is the fleet browse-index keyset position matching
// observability_assets_current_fleet_browse_idx plus scope_id as tie-breaker:
// (asset_kind, provider, source_instance_id, title, asset_id, scope_id).
type AssetKeyset struct {
	AssetKind        string
	Provider         string
	SourceInstanceID string
	Title            string
	AssetID          string
	ScopeID          string
}

// AssetFilter bounds one fleet observability asset list page.
type AssetFilter struct {
	Match AssetMatch
	Grant AssetGrant
	// After is the exclusive keyset position; nil starts from the beginning.
	After *AssetKeyset
	// Limit is the row budget sent to SQL (the handler asks for limit+1).
	Limit int
}

// AssetLookup reads observability_assets_current rows by exact (scope_id,
// asset_id) keys or asset_id, bounded by Grant and Limit.
type AssetLookup struct {
	AssetID    string
	ScopeID    string
	Keys       []AssetKey
	AssetKinds []string
	Grant      AssetGrant
	Limit      int
}

// AssetRow is one allowlisted current-state row from
// observability_assets_current as returned by the fleet endpoints and
// cross-domain enrichments.
type AssetRow struct {
	AssetID           string            `json:"asset_id"`
	AssetKind         string            `json:"asset_kind"`
	Provider          string            `json:"provider"`
	SourceClass       string            `json:"source_class"`
	SourceInstanceID  string            `json:"source_instance_id"`
	ProviderObjectUID string            `json:"provider_object_uid"`
	Title             string            `json:"title"`
	Name              string            `json:"name"`
	FolderTitle       string            `json:"folder_title,omitempty"`
	ServiceName       string            `json:"service_name,omitempty"`
	Namespace         string            `json:"namespace,omitempty"`
	Environment       string            `json:"environment,omitempty"`
	ClusterName       string            `json:"cluster_name,omitempty"`
	State             string            `json:"state,omitempty"`
	Severity          string            `json:"severity,omitempty"`
	SanitizedURL      string            `json:"sanitized_url,omitempty"`
	Tags              []string          `json:"tags"`
	DatasourceUIDs    []string          `json:"datasource_uids"`
	ReferencedMetrics []string          `json:"referenced_metrics"`
	Labels            map[string]string `json:"labels"`
	MetadataSummary   map[string]any    `json:"metadata_summary"`
	ObservedAt        time.Time         `json:"observed_at"`
	ScopeID           string            `json:"scope_id,omitempty"`
}

// keyset returns the row's fleet browse keyset position.
func (r AssetRow) keyset() AssetKeyset {
	return AssetKeyset{
		AssetKind:        r.AssetKind,
		Provider:         r.Provider,
		SourceInstanceID: r.SourceInstanceID,
		Title:            r.Title,
		AssetID:          r.AssetID,
		ScopeID:          r.ScopeID,
	}
}

// escapeLikePattern escapes LIKE metacharacters so q is a literal substring.
func escapeLikePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(q)
}
