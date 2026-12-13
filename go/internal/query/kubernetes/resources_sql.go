// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// objectKeySeparator joins cluster_id and object_id into one exact pair key
// for the repo binding recheck. Unit separator never appears in either id.
const objectKeySeparator = "\x1f"

// liveObjectColumns is the fixed projection every live object read scans.
const liveObjectColumns = `object_id, cluster_id, namespace, kind, api_version, name,
       labels::text, desired_replicas, ready_replicas, pod_phase, image_refs,
       service_account, node_name, hostnames, lb_hostnames, owning_repo_id,
       workload_id, argocd_app, observed_at, scope_id`

// sqlArgs numbers bound parameters as fragments are appended.
type sqlArgs struct{ values []any }

func (a *sqlArgs) add(v any) string {
	a.values = append(a.values, v)
	return fmt.Sprintf("$%d", len(a.values))
}

// grantPredicate binds the access-scoping bound on scope_id. It returns ""
// for an all-scopes caller.
func grantPredicate(g ResourceGrant, args *sqlArgs) string {
	if g.AllScopes {
		return ""
	}
	return fmt.Sprintf("(scope_id = ANY(%s) OR scope_id = ANY(%s))",
		args.add(array.Of(g.AllowedRepositoryIDs)), args.add(array.Of(g.AllowedScopeIDs)))
}

// keyPairPredicate binds an exact (cluster_id, object_id) set. The two ANY
// arms let the primary key serve the probe; the pair arm rechecks exactness
// so a cluster and object from different pairs never cross-match.
func keyPairPredicate(keys []ObjectKey, args *sqlArgs) string {
	clusters := make([]string, 0, len(keys))
	objects := make([]string, 0, len(keys))
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		clusters = append(clusters, k.ClusterID)
		objects = append(objects, k.ObjectID)
		pairs = append(pairs, k.ClusterID+objectKeySeparator+k.ObjectID)
	}
	return fmt.Sprintf("(cluster_id = ANY(%s) AND object_id = ANY(%s) AND cluster_id || chr(31) || object_id = ANY(%s))",
		args.add(array.Of(clusters)), args.add(array.Of(objects)), args.add(array.Of(pairs)))
}

// matchPredicates returns one fixed, parameter-bound fragment per set filter.
// No caller value is ever formatted into SQL text. Each equality on a column
// with a partial "<> ”" index repeats that predicate, so a generic plan can
// still prove the partial-index implication.
func matchPredicates(m ResourceMatch, args *sqlArgs) ([]string, error) {
	var out []string
	if m.ClusterID != "" {
		out = append(out, "cluster_id = "+args.add(m.ClusterID))
	}
	if m.Namespace != "" {
		out = append(out, "namespace = "+args.add(m.Namespace))
	}
	if m.Kind != "" {
		out = append(out, "kind = "+args.add(m.Kind))
	}
	if m.Query != "" {
		out = append(out, "name ILIKE "+args.add("%"+escapeLikePattern(m.Query)+"%"))
	}
	if m.HasLabel {
		raw, err := json.Marshal(map[string]string{m.LabelKey: m.LabelValue})
		if err != nil {
			return nil, fmt.Errorf("encode label filter: %w", err)
		}
		out = append(out, "labels @> "+args.add(string(raw))+"::jsonb")
	}
	if m.ImageRef != "" {
		out = append(out, "image_refs @> ARRAY["+args.add(m.ImageRef)+"]::text[]")
	}
	if m.ServiceAccount != "" {
		out = append(out, "service_account = "+args.add(m.ServiceAccount)+" AND service_account <> ''")
	}
	if m.NodeName != "" {
		out = append(out, "node_name = "+args.add(m.NodeName)+" AND node_name <> ''")
	}
	if m.WorkloadID != "" {
		out = append(out, "workload_id = "+args.add(m.WorkloadID)+" AND workload_id <> ''")
	}
	if m.Environment != "" {
		out = append(out, "environment = "+args.add(m.Environment)+" AND environment <> ''")
	}
	if m.RepoID != "" {
		owning := "(owning_repo_id = " + args.add(m.RepoID) + " AND owning_repo_id <> '')"
		if len(m.RepoObjectKeys) > 0 {
			owning = "(" + owning + " OR " + keyPairPredicate(m.RepoObjectKeys, args) + ")"
		}
		out = append(out, owning)
	}
	return out, nil
}

func whereClause(preds []string) string {
	if len(preds) == 0 {
		return ""
	}
	return "\nWHERE " + strings.Join(preds, "\n  AND ")
}

// BuildListResourcesQuery returns the exact list statement and arguments the
// store runs, so live EXPLAIN proofs plan the shipped SQL. Rows come back in
// browse-index order (cluster_id, namespace, kind, name, object_id).
func BuildListResourcesQuery(f ResourceFilter) (string, []any, error) {
	args := &sqlArgs{}
	preds, err := matchPredicates(f.Match, args)
	if err != nil {
		return "", nil, err
	}
	if g := grantPredicate(f.Grant, args); g != "" {
		preds = append(preds, g)
	}
	if f.After != nil {
		preds = append(preds, fmt.Sprintf("(cluster_id, namespace, kind, name, object_id) > (%s, %s, %s, %s, %s)",
			args.add(f.After.ClusterID), args.add(f.After.Namespace), args.add(f.After.Kind),
			args.add(f.After.Name), args.add(f.After.ObjectID)))
	}
	const order = "\nORDER BY cluster_id, namespace, kind, name, object_id\nLIMIT "
	if f.Match.RepoID != "" {
		// A repo filter bounds the candidates to one repo's objects plus at most
		// RepoBindingMaxObjects bound keys. The fence makes the planner fetch
		// those through owning_repo_idx and the key indexes and sort them,
		// instead of walking browse_idx in ORDER BY order and filtering until
		// LIMIT, which costs the table size when the repo's rows are sparse.
		query := "WITH bound AS MATERIALIZED (\nSELECT " + liveObjectColumns + "\nFROM kubernetes_live_objects_current" +
			whereClause(preds) + "\n)\nSELECT " + liveObjectColumns + "\nFROM bound" + order + args.add(f.Limit)
		return query, args.values, nil
	}
	query := "SELECT " + liveObjectColumns + "\nFROM kubernetes_live_objects_current" + whereClause(preds) +
		order + args.add(f.Limit)
	return query, args.values, nil
}

// summaryGroupColumn maps the closed group_by vocabulary to its column. The
// returned text is a compile-time constant per value, never caller input.
func summaryGroupColumn(g ResourceGroupBy) (string, bool) {
	switch g {
	case GroupByCluster:
		return "cluster_id", true
	case GroupByNamespace:
		return "namespace", true
	case GroupByKind:
		return "kind", true
	case GroupByEnvironment:
		return "environment", true
	case GroupByNodeInstanceType:
		return "node_instance_type", true
	default:
		return "", false
	}
}

// BuildResourceSummaryQuery returns the exact grouped count statement and
// arguments. The window aggregates report totals across every bucket before
// LIMIT cuts the page. The unbound "" bucket is kept, not filtered.
func BuildResourceSummaryQuery(f ResourceSummaryFilter) (string, []any, error) {
	column, ok := summaryGroupColumn(f.GroupBy)
	if !ok {
		return "", nil, fmt.Errorf("%w: unsupported group_by %q", errInvalidResourceFilter, f.GroupBy)
	}
	if f.Offset < 0 || f.Offset > resourceSummaryMaxOffset {
		return "", nil, fmt.Errorf("%w: offset must be between 0 and %d", errInvalidResourceFilter, resourceSummaryMaxOffset)
	}
	args := &sqlArgs{}
	preds, err := matchPredicates(f.Match, args)
	if err != nil {
		return "", nil, err
	}
	if g := grantPredicate(f.Grant, args); g != "" {
		preds = append(preds, g)
	}
	query := `SELECT bucket, object_count, latest_observed_at, earliest_observed_at,
       COUNT(*) OVER () AS total_buckets,
       SUM(object_count) OVER () AS total_objects,
       MAX(latest_observed_at) OVER () AS max_observed_at
FROM (
  SELECT ` + column + ` AS bucket, COUNT(*) AS object_count,
         MAX(observed_at) AS latest_observed_at, MIN(observed_at) AS earliest_observed_at
  FROM kubernetes_live_objects_current` + whereClause(preds) + `
  GROUP BY ` + column + `
) AS grouped
ORDER BY bucket
LIMIT ` + args.add(f.Limit)
	if f.Offset > 0 {
		query += "\nOFFSET " + args.add(f.Offset)
	}
	return query, args.values, nil
}

// BuildLookupLiveObjectsQuery returns the exact identity lookup statement.
func BuildLookupLiveObjectsQuery(l LiveObjectLookup) (string, []any, error) {
	args := &sqlArgs{}
	var preds []string
	switch {
	case l.ObjectID != "":
		preds = append(preds, "object_id = "+args.add(l.ObjectID))
		if l.ClusterID != "" {
			preds = append(preds, "cluster_id = "+args.add(l.ClusterID))
		}
	case len(l.Keys) > 0:
		preds = append(preds, keyPairPredicate(l.Keys, args))
	default:
		return "", nil, fmt.Errorf("%w: object_id or keys are required", errInvalidResourceFilter)
	}
	if g := grantPredicate(l.Grant, args); g != "" {
		preds = append(preds, g)
	}
	const order = "\nORDER BY cluster_id, namespace, kind, name, object_id\nLIMIT "
	if l.ObjectID == "" {
		// Keyed lookups read at most len(Keys) rows by primary key, then sort
		// that set. Without the fence the planner walks the browse index in
		// ORDER BY order and filters until LIMIT, which grows with the table.
		query := "WITH bound AS MATERIALIZED (\nSELECT " + liveObjectColumns + "\nFROM kubernetes_live_objects_current" +
			whereClause(preds) + "\n)\nSELECT " + liveObjectColumns + "\nFROM bound" + order + args.add(l.Limit)
		return query, args.values, nil
	}
	query := "SELECT " + liveObjectColumns + "\nFROM kubernetes_live_objects_current" + whereClause(preds) +
		order + args.add(l.Limit)
	return query, args.values, nil
}
