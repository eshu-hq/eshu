// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// assetKeySeparator joins scope_id and asset_id into one exact pair key for
// graph-bound keyset rechecks. Unit separator never appears in either id.
const assetKeySeparator = "\x1f"

// assetColumns is the fixed allowlisted projection every observability asset
// read scans from observability_assets_current.
const assetColumns = `asset_id, asset_kind, provider, source_class, source_instance_id,
       provider_object_uid, title, name, folder_title, service_name,
       namespace, environment, cluster_name, state, severity,
       sanitized_url, tags, datasource_uids, referenced_metrics,
       labels::text, metadata_summary::text, observed_at, scope_id`

// fleetBrowseOrder matches observability_assets_current_fleet_browse_idx
// (asset_kind, provider, source_instance_id, title, asset_id) with scope_id
// as deterministic primary-key tie-breaker.
const fleetBrowseOrder = "\nORDER BY asset_kind, provider, source_instance_id, title, asset_id, scope_id\nLIMIT "

// sqlArgs numbers bound parameters as fragments are appended.
type sqlArgs struct{ values []any }

func (a *sqlArgs) add(v any) string {
	a.values = append(a.values, v)
	return fmt.Sprintf("$%d", len(a.values))
}

// grantPredicate binds the fail-closed access-scoping bound on scope_id. It
// returns "" for an all-scopes caller.
func grantPredicate(g AssetGrant, args *sqlArgs) string {
	if g.AllScopes {
		return ""
	}
	return fmt.Sprintf("(scope_id = ANY(%s) OR scope_id = ANY(%s))",
		args.add(array.Of(g.AllowedRepositoryIDs)), args.add(array.Of(g.AllowedScopeIDs)))
}

// keyPairPredicate binds an exact (scope_id, asset_id) set. The two ANY arms
// let the primary key serve the probe; the pair arm rechecks exactness so a
// scope and asset from different pairs never cross-match.
func keyPairPredicate(keys []AssetKey, args *sqlArgs) string {
	scopes := make([]string, 0, len(keys))
	ids := make([]string, 0, len(keys))
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		scopes = append(scopes, k.ScopeID)
		ids = append(ids, k.AssetID)
		pairs = append(pairs, k.ScopeID+assetKeySeparator+k.AssetID)
	}
	return fmt.Sprintf("(scope_id = ANY(%s) AND asset_id = ANY(%s) AND scope_id || chr(31) || asset_id = ANY(%s))",
		args.add(array.Of(scopes)), args.add(array.Of(ids)), args.add(array.Of(pairs)))
}

// assetKindsPredicate binds the endpoint's allowed asset_kind family.
func assetKindsPredicate(kinds []string, args *sqlArgs) string {
	switch len(kinds) {
	case 0:
		return ""
	case 1:
		return "asset_kind = " + args.add(kinds[0])
	default:
		sorted := slices.Clone(kinds)
		slices.Sort(sorted)
		return "asset_kind = ANY(" + args.add(array.Of(sorted)) + ")"
	}
}

// matchPredicates returns one fixed, parameter-bound fragment per set filter.
// Equalities on columns with partial indexes repeat the partial predicate so
// Postgres can prove index eligibility under every plan mode.
func matchPredicates(m AssetMatch, args *sqlArgs) ([]string, error) {
	var out []string
	if m.HasBoundKeys {
		if len(m.BoundKeys) == 0 {
			return nil, fmt.Errorf("%w: bound asset keys are empty", errInvalidAssetFilter)
		}
		out = append(out, keyPairPredicate(m.BoundKeys, args))
	}
	if kp := assetKindsPredicate(m.AssetKinds, args); kp != "" {
		out = append(out, kp)
	}
	if m.ScopeID != "" {
		out = append(out, "scope_id = "+args.add(m.ScopeID))
	}
	if m.Provider != "" {
		out = append(out, "provider = "+args.add(m.Provider))
	}
	if m.ServiceName != "" {
		out = append(out, "service_name = "+args.add(m.ServiceName)+" AND service_name <> ''")
	}
	if m.Namespace != "" {
		out = append(out, "namespace = "+args.add(m.Namespace)+" AND namespace <> ''")
	}
	if m.State != "" {
		out = append(out, "state = "+args.add(m.State)+" AND state <> ''")
	}
	if m.Severity != "" {
		out = append(out, "severity = "+args.add(m.Severity)+" AND severity <> ''")
	}
	if m.Query != "" {
		pat := args.add("%" + escapeLikePattern(m.Query) + "%")
		out = append(out, fmt.Sprintf("(title ILIKE %s OR name ILIKE %s)", pat, pat))
	}
	return out, nil
}

func whereClause(preds []string) string {
	if len(preds) == 0 {
		return ""
	}
	return "\nWHERE " + strings.Join(preds, "\n  AND ")
}

// BuildListAssetsQuery returns the exact list SQL statement and arguments the
// store executes, so live EXPLAIN proofs plan the shipped SQL. Rows are
// ordered by (asset_kind, provider, source_instance_id, title, asset_id, scope_id)
// matching observability_assets_current_fleet_browse_idx.
func BuildListAssetsQuery(f AssetFilter) (string, []any, error) {
	args := &sqlArgs{}
	preds, err := matchPredicates(f.Match, args)
	if err != nil {
		return "", nil, err
	}
	if g := grantPredicate(f.Grant, args); g != "" {
		preds = append(preds, g)
	}
	if f.After != nil {
		preds = append(preds, fmt.Sprintf("(asset_kind, provider, source_instance_id, title, asset_id, scope_id) > (%s, %s, %s, %s, %s, %s)",
			args.add(f.After.AssetKind), args.add(f.After.Provider), args.add(f.After.SourceInstanceID),
			args.add(f.After.Title), args.add(f.After.AssetID), args.add(f.After.ScopeID)))
	}
	if f.Match.HasBoundKeys {
		// Graph-bound filters cap candidates to at most GraphBindingMaxAssets
		// primary keys. Materializing the PK lookup prevents Postgres from
		// walking fleet_browse_idx in ORDER BY order across the full table
		// when bound rows are sparse.
		query := "WITH bound AS MATERIALIZED (\nSELECT " + assetColumns + "\nFROM observability_assets_current" +
			whereClause(preds) + "\n)\nSELECT " + assetColumns + "\nFROM bound" + fleetBrowseOrder + args.add(f.Limit)
		return query, args.values, nil
	}
	query := "SELECT " + assetColumns + "\nFROM observability_assets_current" + whereClause(preds) +
		fleetBrowseOrder + args.add(f.Limit)
	return query, args.values, nil
}

// BuildLookupAssetsQuery returns the exact identity lookup SQL statement and
// arguments for keyed enrichment and exact-asset reads.
func BuildLookupAssetsQuery(l AssetLookup) (string, []any, error) {
	args := &sqlArgs{}
	var preds []string
	switch {
	case l.AssetID != "":
		preds = append(preds, "asset_id = "+args.add(l.AssetID))
		if l.ScopeID != "" {
			preds = append(preds, "scope_id = "+args.add(l.ScopeID))
		}
	case len(l.Keys) > 0:
		preds = append(preds, keyPairPredicate(l.Keys, args))
	default:
		return "", nil, fmt.Errorf("%w: asset_id or keys are required", errInvalidAssetFilter)
	}
	if kp := assetKindsPredicate(l.AssetKinds, args); kp != "" {
		preds = append(preds, kp)
	}
	if g := grantPredicate(l.Grant, args); g != "" {
		preds = append(preds, g)
	}
	if l.AssetID == "" {
		query := "WITH bound AS MATERIALIZED (\nSELECT " + assetColumns + "\nFROM observability_assets_current" +
			whereClause(preds) + "\n)\nSELECT " + assetColumns + "\nFROM bound" + fleetBrowseOrder + args.add(l.Limit)
		return query, args.values, nil
	}
	query := "SELECT " + assetColumns + "\nFROM observability_assets_current" + whereClause(preds) +
		fleetBrowseOrder + args.add(l.Limit)
	return query, args.values, nil
}
