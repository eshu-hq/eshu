// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadcore

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Owner liveness stamp row keys (#12438 shape A'). Every CloudResource row
// builder behind the #5007 owner gate stamps these into the node row, so the
// owner ledger's winning_row carries the winning fact's scope and generation
// plus the two verdicts the pre-#12438 summary query re-read from
// fact_records on every count_cloud_resources call. The query-side literals
// live in go/internal/query (winning_row->>'scope_id' and friends); these
// constants are the row-builder side of that contract, mirroring how
// SourceOrderKeyField names the gate's order-key field.
const (
	// OwnerScopeIDField is the row key carrying the winning fact's scope_id
	// (#12427); the stamped summary join keys ingestion_scopes on it.
	OwnerScopeIDField = "scope_id"
	// OwnerGenerationIDField is the row key carrying the winning fact's
	// generation_id; the stamped summary join requires it to still be the
	// scope's active generation at query time.
	OwnerGenerationIDField = "generation_id"
	// OwnerSourceIsTombstoneField is the row key carrying the winning
	// envelope's IsTombstone verdict at row-build time. The AWS, GCP, and
	// Cloudflare builders do not pre-filter tombstone envelopes, so the
	// verdict must ride the row rather than be assumed false.
	OwnerSourceIsTombstoneField = "source_is_tombstone"
	// OwnerSourcePayloadAppSyncKeyField is the row key carrying whether the
	// winning fact's raw payload named aws_appsync_api_key in resource_type
	// or data_type. A historical per-key payload can normalize to a winning
	// resource_type the owner-side guard admits, so the payload verdict
	// cannot be re-derived from the winning row alone.
	OwnerSourcePayloadAppSyncKeyField = "source_payload_appsync_key"
	// OwnerAttributesField is the row key carrying strictly non-secret,
	// allowlisted per-resource-type scalar attributes persisted into
	// graph_node_owner.winning_row->'attributes' (#12976) for indexed
	// Stage 1 filtering on list_cloud_resources and count_cloud_resources.
	OwnerAttributesField = "attributes"
)

// AppSyncAPIKeyResourceType is the payload literal the cloud-resource read
// paths exclude: per-key AppSync API key rows must never become counted
// CloudResource identities.
const AppSyncAPIKeyResourceType = "aws_appsync_api_key" // #nosec G101 -- payload resource_type literal, not a credential

// StampOwnerLiveness writes the #12438 owner liveness stamps for the winning
// envelope into row. It overwrites any existing values for the four keys, so
// a builder can call it once after composing its row and the stamps always
// describe env, never a partially copied sibling row. scope_id and
// generation_id are trimmed to match the #12427 scope stamp; a blank value
// stays blank and the stamped summary join then fails closed for the row
// until a builder with a real scope writes it.
func StampOwnerLiveness(row map[string]any, env facts.Envelope) {
	row[OwnerScopeIDField] = strings.TrimSpace(env.ScopeID)
	row[OwnerGenerationIDField] = strings.TrimSpace(env.GenerationID)
	row[OwnerSourceIsTombstoneField] = env.IsTombstone
	row[OwnerSourcePayloadAppSyncKeyField] = PayloadNamesAppSyncAPIKey(env.Payload)
}

// PayloadNamesAppSyncAPIKey reports whether a raw fact payload names
// aws_appsync_api_key in its resource_type or data_type field, the exact
// payload-side predicate the pre-#12438 summary SQL applied to fact_records.
// The comparison is byte-exact with no trimming, because the SQL side
// compares payload->>'resource_type' with plain equality: a padded value
// names no key on either side, and the build-time stamp, the backfill stamp,
// and the legacy query must all agree on that input.
func PayloadNamesAppSyncAPIKey(payload map[string]any) bool {
	return payloadExactString(payload, "resource_type") == AppSyncAPIKeyResourceType ||
		payloadExactString(payload, "data_type") == AppSyncAPIKeyResourceType
}

// payloadExactString returns payload[key] when it holds a string, verbatim.
// An absent key or a non-string value returns "", mirroring
// payload->>'key' for the string literals this package compares against.
func payloadExactString(payload map[string]any, key string) string {
	value, ok := payload[key].(string)
	if !ok {
		return ""
	}
	return value
}

// StampOwnerAttributes projects strictly non-secret, allowlisted attributes for
// resourceType into row[OwnerAttributesField] so graph_node_owner.winning_row
// carries indexed Stage 1 filterable attributes (#12976). Secrets, tags,
// environment variables, and all unlisted keys are stripped. When no allowlisted
// attributes are present, OwnerAttributesField is deleted from row so the
// partial GIN index stays sparse.
func StampOwnerAttributes(row map[string]any, resourceType string, rawAttributes any) {
	if row == nil {
		return
	}
	var raw map[string]any
	switch typed := rawAttributes.(type) {
	case map[string]any:
		raw = typed
	case map[string]string:
		if len(typed) > 0 {
			raw = make(map[string]any, len(typed))
			for k, v := range typed {
				raw[k] = v
			}
		}
	}
	attrs := cloudinventory.ExtractAllowlistedCloudResourceAttributes(resourceType, raw)
	if len(attrs) == 0 {
		delete(row, OwnerAttributesField)
		return
	}
	row[OwnerAttributesField] = attrs
}

// StampOwnerAttributesFromPayload extracts raw payload["attributes"] and
// stamps strictly allowlisted non-secret attributes onto row.
func StampOwnerAttributesFromPayload(row map[string]any, resourceType string, payload map[string]any) {
	if len(payload) == 0 {
		delete(row, OwnerAttributesField)
		return
	}
	StampOwnerAttributes(row, resourceType, payload["attributes"])
}
