// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

const (
	cloudInventoryAppSyncKeyLifecyclesAttributeKey = "api_key_lifecycles"
	cloudResourceAttributeFilterMaxKeys            = 16
)

// cloudInventoryAppSyncKeyLifecycleAttributes keeps only expiry and deletion
// timestamps from the AppSync lifecycle summary. It drops identifiers,
// descriptions, and every other nested value even if malformed input contains
// them.
func cloudInventoryAppSyncKeyLifecycleAttributes(raw any) []map[string]string {
	elements, ok := raw.([]any)
	if !ok || len(elements) == 0 {
		return nil
	}
	type lifecycle struct {
		attributes map[string]string
		expires    time.Time
		deletes    time.Time
	}
	ordered := make([]lifecycle, 0, len(elements))
	for _, element := range elements {
		item, ok := element.(map[string]any)
		if !ok {
			continue
		}
		attributes := map[string]string{}
		var expires, deletes time.Time
		for _, key := range []string{"expires", "deletes"} {
			value, ok := item[key].(string)
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil {
				continue
			}
			attributes[key] = parsed.UTC().Format(time.RFC3339)
			if key == "expires" {
				expires = parsed
			} else {
				deletes = parsed
			}
		}
		if len(attributes) == 0 {
			continue
		}
		ordered = append(ordered, lifecycle{attributes: attributes, expires: expires, deletes: deletes})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].expires.Equal(ordered[j].expires) {
			return ordered[i].expires.Before(ordered[j].expires)
		}
		return ordered[i].deletes.Before(ordered[j].deletes)
	})
	if len(ordered) == 0 {
		return nil
	}
	result := make([]map[string]string, 0, len(ordered))
	for _, item := range ordered {
		result = append(result, item.attributes)
	}
	return result
}

// extractAllowlistedCloudResourceAttributes forwards to the shared non-secret
// per-resource-type allowlist in internal/correlation/cloudinventory so reducer
// materialization, backfill, and query enrichment share one source of truth.
func extractAllowlistedCloudResourceAttributes(resourceType string, raw map[string]any) map[string]any {
	return cloudinventory.ExtractAllowlistedCloudResourceAttributes(resourceType, raw)
}

// parseCloudResourceAttributeFilters parses and strictly validates the
// attributes (exact containment) and attribute_prefix (case-insensitive prefix)
// query parameters against the closed non-secret attribute allowlist.
func parseCloudResourceAttributeFilters(w http.ResponseWriter, r *http.Request, filter *cloudResourceListFilter) bool {
	if raw := strings.TrimSpace(QueryParam(r, "attributes")); raw != "" {
		attrs, err := decodeAllowlistedAttributeExactFilter(raw)
		if err != nil {
			WriteError(w, http.StatusBadRequest, err.Error())
			return false
		}
		filter.Attributes = attrs
	}
	if raw := strings.TrimSpace(QueryParam(r, "attribute_prefix")); raw != "" {
		prefixes, err := decodeAllowlistedAttributePrefixFilter(raw)
		if err != nil {
			WriteError(w, http.StatusBadRequest, err.Error())
			return false
		}
		filter.AttributePrefix = prefixes
	}
	return true
}

func decodeAllowlistedAttributeExactFilter(raw string) (map[string]any, error) {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed == nil {
		return nil, fmt.Errorf("attributes must be a JSON object of allowlisted attribute key-value pairs")
	}
	if len(parsed) == 0 {
		return nil, nil
	}
	if len(parsed) > cloudResourceAttributeFilterMaxKeys {
		return nil, fmt.Errorf("attributes accepts at most %d keys", cloudResourceAttributeFilterMaxKeys)
	}
	out := make(map[string]any, len(parsed))
	for key, val := range parsed {
		k := strings.TrimSpace(key)
		if !cloudinventory.IsAllowlistedCloudResourceAttributeKey(k) {
			return nil, fmt.Errorf("attributes key %q is not in the allowlisted non-secret attribute set", key)
		}
		if cloudinventory.IsAllowlistedCloudResourceBoolAttributeKey(k) {
			b, ok := val.(bool)
			if !ok {
				return nil, fmt.Errorf("attributes[%q] must be a boolean", k)
			}
			out[k] = b
			continue
		}
		s, ok := val.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, fmt.Errorf("attributes[%q] must be a non-empty string", k)
		}
		out[k] = strings.TrimSpace(s)
	}
	return out, nil
}

func decodeAllowlistedAttributePrefixFilter(raw string) (map[string]string, error) {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed == nil {
		return nil, fmt.Errorf("attribute_prefix must be a JSON object of allowlisted attribute key-prefix pairs")
	}
	if len(parsed) == 0 {
		return nil, nil
	}
	if len(parsed) > cloudResourceAttributeFilterMaxKeys {
		return nil, fmt.Errorf("attribute_prefix accepts at most %d keys", cloudResourceAttributeFilterMaxKeys)
	}
	out := make(map[string]string, len(parsed))
	for key, val := range parsed {
		k := strings.TrimSpace(key)
		if !cloudinventory.IsAllowlistedCloudResourceAttributeKey(k) {
			return nil, fmt.Errorf("attribute_prefix key %q is not in the allowlisted non-secret attribute set", key)
		}
		s, ok := val.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, fmt.Errorf("attribute_prefix[%q] must be a non-empty string", k)
		}
		out[k] = strings.TrimSpace(s)
	}
	return out, nil
}

func canonicalCloudResourceJSON(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// escapeJSONStringBody encodes s as a JSON string without HTML escaping and
// strips the surrounding quotes so it matches PostgreSQL jsonb::text escaping
// byte-for-byte for characters such as `"` and `\`.
func escapeJSONStringBody(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return s
	}
	encoded := strings.TrimSuffix(buf.String(), "\n")
	if len(encoded) >= 2 && encoded[0] == '"' && encoded[len(encoded)-1] == '"' {
		return encoded[1 : len(encoded)-1]
	}
	return encoded
}

// cloudResourceQueryCondition builds the indexed q predicate spanning both the
// 9 scalar owner columns (migration 447 trigram GIN) and allowlisted attribute
// values (migration 528 trigram GIN + jsonb_each_text exact value check so
// JSON key names never false-match).
func cloudResourceQueryCondition(rawQuery string, bind func(any) string) string {
	lowerQ := strings.ToLower(rawQuery)
	scalarLike := bind("%" + querycontract.EscapeLikeLiteral(lowerQ) + "%")
	attrsLike := bind("%" + querycontract.EscapeLikeLiteral(escapeJSONStringBody(lowerQ)) + "%")
	q := bind(rawQuery)
	scalarBranch := "(" + cloudResourceSearchTextExpr + " LIKE " + scalarLike + ` ESCAPE '\'` +
		" AND (strpos(lower(COALESCE(owner.winning_row->>'name', '')), lower(" + q + ")) > 0" +
		" OR strpos(lower(owner.uid), lower(" + q + ")) > 0" +
		" OR strpos(lower(COALESCE(owner.winning_row->>'arn', '')), lower(" + q + ")) > 0" +
		" OR strpos(lower(COALESCE(owner.winning_row->>'resource_type', '')), lower(" + q + ")) > 0" +
		" OR strpos(lower(COALESCE(owner.winning_row->>'service_name', '')), lower(" + q + ")) > 0" +
		" OR strpos(lower(COALESCE(owner.winning_row->>'service_kind', '')), lower(" + q + ")) > 0" +
		" OR strpos(lower(COALESCE(owner.winning_row->>'region', '')), lower(" + q + ")) > 0" +
		" OR strpos(lower(COALESCE(owner.winning_row->>'account_id', '')), lower(" + q + ")) > 0" +
		" OR strpos(lower(COALESCE(owner.winning_row->>'state', '')), lower(" + q + ")) > 0))"
	attrsBranch := "(owner.winning_row ? 'attributes'" +
		" AND " + migrations.CloudResourceOwnerAttrsTextSQL("owner.") + " LIKE " + attrsLike + ` ESCAPE '\'` +
		" AND EXISTS (SELECT 1 FROM jsonb_each_text(owner.winning_row->'attributes') AS attr(k, v)" +
		" WHERE strpos(lower(attr.v), lower(" + q + ")) > 0))"
	return "(" + scalarBranch + " OR " + attrsBranch + ")"
}

// appendCloudResourceAttributeFilterConditions appends indexed Stage 1
// predicates for structured exact containment (migration 527 jsonb_path_ops)
// and case-insensitive attribute prefix matching (migration 528 pg_trgm +
// bound key extraction).
func appendCloudResourceAttributeFilterConditions(
	conditions []string,
	attrs map[string]any,
	prefixes map[string]string,
	bind func(any) string,
) []string {
	if len(attrs) == 0 && len(prefixes) == 0 {
		return conditions
	}
	conditions = append(conditions, migrations.CloudResourceOwnerAttrsPartialWhereSQL("owner."))
	if len(attrs) > 0 {
		conditions = append(conditions, "owner.winning_row->'attributes' @> "+bind(canonicalCloudResourceJSON(attrs))+"::jsonb")
	}
	if len(prefixes) > 0 {
		keys := make([]string, 0, len(prefixes))
		for k := range prefixes {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			lowerPrefix := strings.ToLower(strings.TrimSpace(prefixes[k]))
			needle := `"` + k + `": "` + escapeJSONStringBody(lowerPrefix)
			if cloudinventory.IsAllowlistedCloudResourceBoolAttributeKey(k) {
				needle = `"` + k + `": ` + escapeJSONStringBody(lowerPrefix)
			}
			trgmLike := bind("%" + querycontract.EscapeLikeLiteral(needle) + "%")
			keyArg := bind(k)
			prefixLike := bind(querycontract.EscapeLikeLiteral(lowerPrefix) + "%")
			conditions = append(conditions,
				migrations.CloudResourceOwnerAttrsTextSQL("owner.")+" LIKE "+trgmLike+` ESCAPE '\'`,
				"lower(COALESCE(owner.winning_row->'attributes'->>"+keyArg+", '')) LIKE "+prefixLike+` ESCAPE '\'`,
			)
		}
	}
	return conditions
}

func mergeGraphCloudResourceAttributes(resourceType string, graphRow map[string]any, base map[string]any) map[string]any {
	merged := map[string]any{}
	for k, v := range base {
		merged[k] = v
	}
	setIfAbsent := func(attrKey, graphKey string) {
		if _, exists := merged[attrKey]; !exists {
			if v := StringVal(graphRow, graphKey); v != "" {
				merged[attrKey] = v
			}
		}
	}
	switch strings.TrimSpace(resourceType) {
	case "aws_ec2_instance":
		setIfAbsent("ami_id", "ami_id")
		setIfAbsent("display_name", "display_name")
		setIfAbsent("launch_template_id", "launch_template_id")
		setIfAbsent("autoscaling_group_name", "autoscaling_group_name")
	case "aws_rds_db_instance", "aws_rds_db_cluster":
		setIfAbsent("engine", "rds_engine")
		if _, exists := merged["multi_az"]; !exists {
			if b, ok := graphRow["rds_multi_az"].(bool); ok {
				merged["multi_az"] = b
			}
		}
	case "aws_lambda_function", "lambda.function":
		setIfAbsent("image_uri", "running_image_ref")
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

type cloudResourceEnrichTarget struct {
	UID               string
	ResourceType      string
	SourceFactID      string
	ARN               string
	OwnerOrigin       string
	OwnerRepo         string
	OwnerStateAddress string
}

func loadCloudResourceEnrichmentTargets(
	ctx context.Context,
	queryer db.Queryer,
	uids []string,
) (map[string]cloudResourceEnrichTarget, []string, []string, error) {
	rows, err := queryer.QueryContext(ctx, `
SELECT owner.uid,
       COALESCE(owner.winning_row->>'resource_type', ''),
       COALESCE(owner.winning_row->>'source_fact_id', ''),
       COALESCE(`+cloudResourceOwnerRawIdentityExpr+`, ''),
       COALESCE(owner.winning_row->>'management_origin', ''),
       COALESCE(owner.winning_row->>'owning_repo_id', ''),
       COALESCE(owner.winning_row->>'terraform_state_address', '')
FROM graph_node_owner AS owner
WHERE owner.uid = ANY($1::text[])`, uids)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load cloud resource enrichment targets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	targets := make(map[string]cloudResourceEnrichTarget, len(uids))
	var sourceFactIDs, arns []string
	seenSrc := map[string]struct{}{}
	seenARN := map[string]struct{}{}
	for rows.Next() {
		var t cloudResourceEnrichTarget
		if err := rows.Scan(&t.UID, &t.ResourceType, &t.SourceFactID, &t.ARN, &t.OwnerOrigin, &t.OwnerRepo, &t.OwnerStateAddress); err != nil {
			return nil, nil, nil, fmt.Errorf("scan cloud resource enrichment target: %w", err)
		}
		targets[t.UID] = t
		if sf := strings.TrimSpace(t.SourceFactID); sf != "" {
			if _, ok := seenSrc[sf]; !ok {
				seenSrc[sf] = struct{}{}
				sourceFactIDs = append(sourceFactIDs, sf)
			}
		}
		if arn := strings.TrimSpace(t.ARN); arn != "" {
			if _, ok := seenARN[arn]; !ok {
				seenARN[arn] = struct{}{}
				arns = append(arns, arn)
			}
		}
	}
	return targets, sourceFactIDs, arns, rows.Err()
}
