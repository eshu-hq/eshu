// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	azurev1 "github.com/eshu-hq/eshu-sdk/factschema/azure/v1"
	cloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	cloudruntime "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

const (
	cloudInventoryActiveStateByARNRead      = "cloud_inventory_active_state_by_arn"
	cloudInventoryActiveStateMultiCloudRead = "cloud_inventory_active_state_multicloud"
)

// This file is deliberately NOT named factschema_decode*.go, even though it
// decodes through the sdk/go/factschema seam: that naming is the glob
// go/internal/payloadusage's gate-2 payload-usage manifest uses to discover
// NEW decode<Kind> seams (ParseDecodeSeamsGlob, LoaderDir =
// go/internal/storage/postgres). aws_resource and azure_cloud_resource
// already have a canonical reducer-side seam (decodeAWSResource,
// decodeAzureCloudResource in go/internal/reducer/schemadecode/factschema_decode*.go) that
// already gates account_id/subscription_id as required, declared fields; a
// second same-named-pattern seam here for the SAME fact kind would give the
// manifest TWO KindManifest entries sharing one FactKind constant, which
// go/internal/payloadusage's single-entry-per-FactKind lookups (e.g.
// TestLoadCoversWiredAzureKinds's byKind map) are not designed to
// disambiguate, and would add no real coverage since the field is already
// required and already tracked. This mirrors the established precedent in
// secret/trustchain/anchor_decode.go, which decodes several fact kinds
// (e.g. factsidentity.AWSIAMPrincipalFactKind, already seamed by
// go/internal/reducer/facts/schema/factschema_decode.go's decodeAWSIAMPrincipal) the same
// way, through factschema.Decode* directly, in a file intentionally outside
// the factschema_decode*.go glob.

// decodeAWSResourceForCloudInventory decodes one aws_resource envelope into
// the typed awsv1.Resource struct through the sdk/go/factschema seam,
// returning a self-classifying *pgshared.FactDecodeError when a required
// identity field (account_id, resource_id, region, resource_type) is
// missing, JSON null, or the wrong JSON type.
//
// PostgresCloudInventoryEvidenceLoader (cloud_inventory_evidence.go) is the
// caller: it routes account_id resolution through this seam instead of a
// tolerant raw map[string]any + coerceJSONString lookup (#5881 review
// follow-up to #5238), because account_id is a REQUIRED identity field on
// every aws_resource fact -- the collector emitter (awscloud.
// NewResourceEnvelope) validates it non-empty, and the #5238 rollout-gap
// signal (cloud_inventory_rollout_signal.go) depends on that being
// structurally true: coerceJSONString would otherwise silently accept a
// missing account_id as "" or a non-string JSON value (a number, bool,
// object) as its stringified form, masking a malformed fact as valid data
// instead of rejecting it.
func decodeAWSResourceForCloudInventory(env facts.Envelope) (awsv1.Resource, error) {
	resource, err := factschema.DecodeAWSResource(pgshared.FactschemaEnvelope(env))
	if err != nil {
		return awsv1.Resource{}, pgshared.NewFactDecodeError(factschema.FactKindAWSResource, err)
	}
	return resource, nil
}

// decodeAzureCloudResourceForCloudInventory decodes one azure_cloud_resource
// envelope into the typed azurev1.CloudResource struct through the
// sdk/go/factschema seam, returning a self-classifying
// *pgshared.FactDecodeError when a required identity field (arm_resource_id,
// resource_type, subscription_id, location) is missing, JSON null, or the
// wrong JSON type. See decodeAWSResourceForCloudInventory's doc comment for
// why this loader routes AWS and Azure identity resolution through the typed
// contract instead of a tolerant raw lookup; subscription_id is Azure's
// REQUIRED counterpart to AWS account_id, validated non-empty by the
// collector emitter (azure.NewResourceEnvelope).
func decodeAzureCloudResourceForCloudInventory(env facts.Envelope) (azurev1.CloudResource, error) {
	resource, err := factschema.DecodeAzureCloudResource(pgshared.FactschemaEnvelope(env))
	if err != nil {
		return azurev1.CloudResource{}, pgshared.NewFactDecodeError(factschema.FactKindAzureCloudResource, err)
	}
	return resource, nil
}

// cloudInventoryResolveAccountID resolves one provider fact's raw account/
// project/subscription identity for cloudInventoryRecordFromRow
// (cloud_inventory_evidence.go). For AWS and Azure -- both REQUIRED fields in
// their typed factschema contract -- it decodes the full envelope through
// decodeAWSResourceForCloudInventory / decodeAzureCloudResourceForCloudInventory
// and rejects the row (ok=false) when that decode fails, rather than falling
// back to a raw lookup. GCP's project_id is genuinely OPTIONAL in its typed
// contract (an org/folder-level Cloud Asset Inventory asset has none), so it
// keeps the pre-existing raw map[string]any + coerceJSONString lookup;
// mapping.accountIDFallback (GCP only) still applies afterward for a blank
// value.
//
// The typed decode dispatches at schema major "1"
// (pgshared.DefaultSchemaMajorVersion) rather than reading
// fact_records.schema_version, which this loader's SQL does not select: both
// collectors emit only major 1 today (cloud.AWSResourceSchemaVersion,
// cloud.AzureCloudResourceSchemaVersion = "1.0.0"), and this loader already
// hardcodes v1 payload key names throughout (account_id, resource_id,
// region, resource_type, ...), so this adds no new versioning assumption. A
// future schema major bump for either fact kind needs this loader's SQL,
// this dispatch, and every other v1 key-name assumption here updated
// together.
func cloudInventoryResolveAccountID(
	factKind string,
	mapping cloudInventorySourceFactMapping,
	decoded map[string]any,
) (string, bool) {
	switch factKind {
	case cloud.AWSResourceFactKind:
		resource, err := decodeAWSResourceForCloudInventory(facts.Envelope{
			FactKind:      factKind,
			SchemaVersion: pgshared.DefaultSchemaMajorVersion,
			Payload:       decoded,
		})
		if err != nil {
			return "", false
		}
		return strings.TrimSpace(resource.AccountID), true
	case cloud.AzureCloudResourceFactKind:
		resource, err := decodeAzureCloudResourceForCloudInventory(facts.Envelope{
			FactKind:      factKind,
			SchemaVersion: pgshared.DefaultSchemaMajorVersion,
			Payload:       decoded,
		})
		if err != nil {
			return "", false
		}
		return strings.TrimSpace(resource.SubscriptionID), true
	case cloud.CloudflareZoneFactKind,
		cloud.CloudflareDNSRecordFactKind,
		cloud.CloudflareWAFRulesetFactKind,
		cloud.CloudflareZeroTrustTunnelFactKind,
		cloud.CloudflareAccessAppFactKind,
		cloud.CloudflareLogpushJobFactKind:
		return cloudInventoryResolveCloudflareAccountID(factKind, decoded)
	default:
		return strings.TrimSpace(tfstate.CoerceJSONString(decoded[mapping.accountIDKey])), true
	}
}

// boundedCloudInventoryAttributes extracts the bounded attributes map from the
// decoded provider payload. It keeps only non-blank string keys (cap 64 keys)
// whose values are string, bool, json.Number, float64, int64, int, or []any of
// strings.
// Everything else is dropped. This is defense-in-depth; the collector already
// bounds attributes before emission.
func boundedCloudInventoryAttributes(raw any) map[string]any {
	object, ok := raw.(map[string]any)
	if !ok || len(object) == 0 {
		return nil
	}
	out := make(map[string]any, len(object))
	for key, value := range object {
		if strings.TrimSpace(key) == "" {
			continue
		}
		if len(out) >= maxCloudInventoryAttributeKeys {
			break
		}
		switch v := value.(type) {
		case string:
			out[key] = v
		case bool:
			out[key] = v
		case float64:
			out[key] = v
		case int64:
			out[key] = v
		case int:
			out[key] = v
		case json.Number:
			out[key] = v
		case []any:
			strs := make([]string, 0, len(v))
			for _, elem := range v {
				if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
					strs = append(strs, s)
				}
			}
			if len(strs) > 0 {
				out[key] = strs
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// LoadActiveTerraformStateMatchesByARN queries active, non-tombstone
// terraform_state_resource rows claiming any of the candidate AWS ARNs via the
// migration-180 partial ARN index and resolves each match's active snapshot
// lineage.
func (l PostgresCloudInventoryEvidenceLoader) LoadActiveTerraformStateMatchesByARN(
	ctx context.Context,
	_ string,
	_ string,
	arns []string,
) ([]reducertfstatecloud.ActiveStateARNMatch, error) {
	if l.DB == nil {
		return nil, fmt.Errorf("terraform state ARN lookup database is required")
	}
	cleanARNs := make([]string, 0, len(arns))
	seenARN := make(map[string]struct{}, len(arns))
	for _, arn := range arns {
		trimmed := strings.TrimSpace(arn)
		if trimmed == "" {
			continue
		}
		if _, exists := seenARN[trimmed]; exists {
			continue
		}
		seenARN[trimmed] = struct{}{}
		cleanARNs = append(cleanARNs, trimmed)
	}
	sort.Strings(cleanARNs)
	if len(cleanARNs) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(cleanARNs)
	if err != nil {
		return nil, fmt.Errorf("marshal terraform state aws arn allowlist: %w", err)
	}
	rows, err := l.DB.QueryContext(
		db.WithQuerySummary(ctx, cloudInventoryActiveStateByARNRead),
		ListActiveTerraformStateMatchesForAWSARNsQuery,
		string(encoded),
	)
	if err != nil {
		return nil, fmt.Errorf("query active terraform state matches by arn: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var matches []reducertfstatecloud.ActiveStateARNMatch
	for rows.Next() {
		var m reducertfstatecloud.ActiveStateARNMatch
		if err := rows.Scan(
			&m.ARN,
			&m.StateScopeID,
			&m.StateGenerationID,
			&m.Address,
			&m.ResourceType,
			&m.Lineage,
		); err != nil {
			return nil, fmt.Errorf("scan active terraform state match by arn: %w", err)
		}
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active terraform state matches by arn: %w", err)
	}
	return matches, nil
}

func (l PostgresCloudInventoryEvidenceLoader) appendTerraformOriginEvidence(
	ctx context.Context,
	scopeID string,
	generationID string,
	records []cloudinventory.CloudInventoryRecord,
) ([]cloudinventory.CloudInventoryRecord, error) {
	if len(records) == 0 {
		return records, nil
	}

	var awsARNs []string
	var multiCloudIDs []string
	seenAWS := map[string]struct{}{}
	seenOther := map[string]struct{}{}
	for _, record := range records {
		if record.SourceLayer != cloudinventory.SourceLayerObserved {
			continue
		}
		id := strings.TrimSpace(record.RawIdentity)
		if id == "" {
			continue
		}
		switch record.Provider {
		case cloudinventory.ProviderAWS:
			if _, ok := seenAWS[id]; !ok {
				seenAWS[id] = struct{}{}
				awsARNs = append(awsARNs, id)
			}
		case cloudinventory.ProviderGCP, cloudinventory.ProviderAzure:
			if _, ok := seenOther[id]; !ok {
				seenOther[id] = struct{}{}
				multiCloudIDs = append(multiCloudIDs, id)
			}
		}
	}

	matchesByKey := map[string][]reducertfstatecloud.ActiveStateARNMatch{}
	if len(awsARNs) > 0 {
		awsMatches, err := l.LoadActiveTerraformStateMatchesByARN(ctx, scopeID, generationID, awsARNs)
		if err != nil {
			return nil, err
		}
		for _, match := range awsMatches {
			arn := strings.TrimSpace(match.ARN)
			if arn == "" {
				continue
			}
			matchesByKey[arn] = append(matchesByKey[arn], match)
		}
	}
	if len(multiCloudIDs) > 0 {
		multiMatches, err := l.loadActiveTerraformStateMatchesForMultiCloud(ctx, multiCloudIDs)
		if err != nil {
			return nil, err
		}
		for _, match := range multiMatches {
			k := cloudInventoryMatchKey(match.ARN)
			matchesByKey[k] = append(matchesByKey[k], match)
		}
	}

	uniqueMatchesByIdentity := map[string]reducertfstatecloud.ActiveStateARNMatch{}
	for _, record := range records {
		if record.SourceLayer != cloudinventory.SourceLayerObserved {
			continue
		}
		key := cloudInventoryMatchKeyForProvider(record.Provider, record.RawIdentity)
		unique := dedupeActiveStateMatches(matchesByKey[key])
		if len(unique) == 1 {
			uniqueMatchesByIdentity[key] = unique[0]
		}
	}
	if len(uniqueMatchesByIdentity) == 0 {
		return records, nil
	}

	configByStateScope, err := l.loadTerraformConfigByStateScope(ctx, uniqueMatchesByIdentity)
	if err != nil {
		return nil, err
	}

	out := make([]cloudinventory.CloudInventoryRecord, 0, len(records)+len(uniqueMatchesByIdentity)*2)
	out = append(out, records...)
	emitted := make(map[string]struct{}, len(uniqueMatchesByIdentity))
	for _, record := range records {
		if record.SourceLayer != cloudinventory.SourceLayerObserved {
			continue
		}
		matchKey := cloudInventoryMatchKeyForProvider(record.Provider, record.RawIdentity)
		match, ok := uniqueMatchesByIdentity[matchKey]
		if !ok {
			continue
		}
		dedupeRecordKey := record.Provider + "\x00" + record.RawIdentity
		if _, already := emitted[dedupeRecordKey]; already {
			continue
		}
		emitted[dedupeRecordKey] = struct{}{}

		out = append(out, cloudinventory.CloudInventoryRecord{
			Provider:     record.Provider,
			FactKind:     cloud.TerraformStateResourceFactKind,
			RawIdentity:  record.RawIdentity,
			ResourceType: record.ResourceType,
			AccountID:    record.AccountID,
			SourceLayer:  cloudinventory.SourceLayerApplied,
		})
		if lookupConfigResourceRow(configByStateScope[match.StateScopeID], match.Address) != nil {
			out = append(out, cloudinventory.CloudInventoryRecord{
				Provider:     record.Provider,
				FactKind:     "terraform_config_resource",
				RawIdentity:  record.RawIdentity,
				ResourceType: record.ResourceType,
				AccountID:    record.AccountID,
				SourceLayer:  cloudinventory.SourceLayerDeclared,
			})
		}
	}
	return out, nil
}

func lookupConfigResourceRow(
	configRows map[string]*cloudruntime.ResourceRow,
	address string,
) *cloudruntime.ResourceRow {
	if len(configRows) == 0 {
		return nil
	}
	if row := configRows[address]; row != nil {
		return row
	}
	stripped, ok := tfstate.StripTrailingIndexSuffix(address)
	if !ok || stripped == "" || stripped == address {
		return nil
	}
	return configRows[stripped]
}

func (l PostgresCloudInventoryEvidenceLoader) loadActiveTerraformStateMatchesForMultiCloud(
	ctx context.Context,
	identities []string,
) ([]reducertfstatecloud.ActiveStateARNMatch, error) {
	if len(identities) == 0 {
		return nil, nil
	}
	sort.Strings(identities)
	encoded, err := json.Marshal(identities)
	if err != nil {
		return nil, fmt.Errorf("marshal multi-cloud identity allowlist: %w", err)
	}
	rows, err := l.DB.QueryContext(
		db.WithQuerySummary(ctx, cloudInventoryActiveStateMultiCloudRead),
		clouddrift.ListActiveStateResourcesForMultiCloudIdentitiesQuery,
		string(encoded),
	)
	if err != nil {
		return nil, fmt.Errorf("query active multi-cloud terraform state matches: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var matches []reducertfstatecloud.ActiveStateARNMatch
	for rows.Next() {
		var scopeID, generationID, address, matchedIdentity string
		var payload []byte
		if err := rows.Scan(&scopeID, &generationID, &address, &matchedIdentity, &payload); err != nil {
			return nil, fmt.Errorf("scan active multi-cloud terraform state match: %w", err)
		}
		if len(payload) > 0 {
			var stateMeta struct {
				Mode string `json:"mode"`
			}
			if err := json.Unmarshal(payload, &stateMeta); err == nil && strings.EqualFold(strings.TrimSpace(stateMeta.Mode), "data") {
				continue
			}
		}
		matches = append(matches, reducertfstatecloud.ActiveStateARNMatch{
			ARN:               strings.TrimSpace(matchedIdentity),
			StateScopeID:      strings.TrimSpace(scopeID),
			StateGenerationID: strings.TrimSpace(generationID),
			Address:           strings.TrimSpace(address),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active multi-cloud terraform state matches: %w", err)
	}
	return matches, nil
}

func dedupeActiveStateMatches(matches []reducertfstatecloud.ActiveStateARNMatch) []reducertfstatecloud.ActiveStateARNMatch {
	if len(matches) == 0 {
		return nil
	}
	out := make([]reducertfstatecloud.ActiveStateARNMatch, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		scopeID := strings.TrimSpace(match.StateScopeID)
		address := strings.TrimSpace(match.Address)
		lineage := strings.TrimSpace(match.Lineage)
		if scopeID == "" || address == "" {
			continue
		}
		key := scopeID + "\x00" + lineage + "\x00" + address
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		match.StateScopeID = scopeID
		match.Address = address
		match.Lineage = lineage
		out = append(out, match)
	}
	return out
}

func cloudInventoryMatchKeyForProvider(provider, rawIdentity string) string {
	trimmed := strings.TrimSpace(rawIdentity)
	if provider == cloudinventory.ProviderAzure || strings.HasPrefix(strings.ToLower(trimmed), clouddrift.AzureStateIdentityPrefix) {
		return strings.ToLower(trimmed)
	}
	if provider == cloudinventory.ProviderGCP {
		return clouddrift.NormalizeTerraformGCPIdentity(trimmed)
	}
	return trimmed
}

func cloudInventoryMatchKey(identity string) string {
	trimmed := strings.TrimSpace(identity)
	if strings.HasPrefix(strings.ToLower(trimmed), clouddrift.AzureStateIdentityPrefix) {
		return strings.ToLower(trimmed)
	}
	return clouddrift.NormalizeTerraformGCPIdentity(trimmed)
}
