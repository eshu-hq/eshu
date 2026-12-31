// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	cloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	cloudruntime "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// maxCloudInventoryAttributeKeys caps how many top-level keys any cloud
// inventory attributes map (raw-passthrough or allowlisted) may carry. It is
// defense in depth against a malformed or unexpectedly large provider payload;
// every allowlist defined in this file is already far smaller than the cap.
const maxCloudInventoryAttributeKeys = 64

// PostgresCloudInventoryEvidenceLoader reads the provider cloud-inventory source
// facts for one scope generation and maps each provider payload into the shared
// cloudinventory.CloudInventoryRecord shape the admission path consumes. It is the
// concrete implementation of cloudinventory.CloudInventoryEvidenceLoader for the
// multi-cloud admission domain (issues #1997, #1998).
//
// The loader is read-only and side-effect free: it does not resolve canonical
// identity, fold records, or write anything. Identity resolution and evidence
// folding belong to the admission handler so a stale generation that this loader
// happens to read can still be superseded before any canonical write.
type PostgresCloudInventoryEvidenceLoader struct {
	// DB executes the bounded source-fact read.
	DB db.Queryer
	// IncludeTerraformStateEvidence, when true (or when ConfigResolver is set),
	// enriches admitted inventory records with exact active
	// terraform_state_resource (SourceLayerApplied) and resolved Terraform config
	// (SourceLayerDeclared) layers so management_origin folds
	// declared > applied > observed.
	IncludeTerraformStateEvidence bool
	// ConfigResolver anchors a state_snapshot:* scope to the owning Terraform
	// config repository commit so matched state resources backed by config
	// receive SourceLayerDeclared evidence.
	ConfigResolver drift.AWSCloudRuntimeDriftConfigResolver
	// OverlaidConfig overrides the config commit read when set.
	OverlaidConfig func(ctx context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error)
	// Logger, when set, records bounded skip diagnostics for rows the loader
	// could not decode. Nil disables loader logging.
	Logger *slog.Logger
}

// cloudInventorySourceFactMapping describes how one provider inventory source
// fact kind maps onto the shared admission record: which provider token it
// carries and which payload key holds the provider resource type.
type cloudInventorySourceFactMapping struct {
	provider          string
	resourceTypeKey   string
	fixedResourceType string
	// accountIDKey is the payload key holding this provider's raw account/
	// tenant identifier: "account_id" for aws_resource, "project_id" for
	// gcp_cloud_resource, "subscription_id" for azure_cloud_resource. Reading
	// it here needs no new collector work for AWS and Azure: both emitters
	// validate and write their field as a REQUIRED identity value
	// (sdk/go/factschema/aws/v1/resource.go, .../azure/v1/resource.go --
	// AccountID/SubscriptionID are non-pointer, decode-rejected if absent). GCP
	// is different and weaker: sdk/go/factschema/gcp/v1/resource.go's ProjectID
	// is OPTIONAL (`*string`, `omitempty`) and the emitter itself documents it
	// "may be empty for a resource whose full resource name carries no
	// derivable project segment" -- an org-level or folder-level Cloud Asset
	// Inventory asset genuinely has no project. accountIDFallback below closes
	// the derivable subset of that gap; the true org/folder case is a real,
	// unavoidable exclusion from project_id-filtered reads, not a bug (see
	// TestPostgresCloudInventoryEvidenceLoaderGCPBlankProjectIDWithNoDerivableSegment).
	// Issue #5238's GET /api/v0/cloud/inventory account_id/project_id/
	// subscription_id selectors resolve against the value this key extracts,
	// carried onto the canonical reducer_cloud_resource_identity payload as
	// "account_id" uniformly across providers (mirroring the account_id field
	// go/internal/reducer/{aws,gcp,azure}_resource_materialization.go already
	// writes onto graph_node_owner.winning_row for GET /api/v0/cloud/resources).
	accountIDKey string
	// accountIDFallback, when set, derives the account identifier from the raw
	// provider identity (rawIdentity, the same value cloudInventoryRecordFromRow
	// already reads from the SQL COALESCE) when accountIDKey's payload value is
	// blank. Only GCP sets this: full_resource_name embeds "projects/<id>/" for
	// any project-scoped asset (the same segment the collector derives at
	// emission time into project_id in the common case), so a blank project_id key can
	// still often be recovered here even when the collector's own derivation
	// somehow didn't populate it. It does NOT close every gap: an asset whose
	// full_resource_name has no "projects/" segment at all (an org- or
	// folder-level CAI asset) has no project by definition, and this fallback
	// correctly leaves AccountID blank for it too.
	accountIDFallback func(rawIdentity string) string
	// surfacesAttributes gates whether the loader carries the RAW payload
	// attributes map onto the admission record, unfiltered beyond
	// boundedCloudInventoryAttributes' type/cap bounding. Only GCP typed-depth
	// facts produce a bounded, redaction-safe attributes map vetted end to end
	// for the cloud inventory readback, so this stays true for GCP only.
	// surfacesAttributes and attributeAllowlist are mutually exclusive: a
	// mapping uses the raw-passthrough path (GCP) or the closed-allowlist path
	// (AWS, Azure), never both.
	surfacesAttributes bool
	// attributeAllowlist, when set, gates the loader to a bounded, CLOSED
	// per-provider allowlist instead of the raw passthrough. AWS and Azure
	// resource facts carry an attributes map of raw provider fields (e.g. uri,
	// cluster_arn, arm_resource_id) that the route contract must never surface;
	// the allowlist keeps only explicitly named safe evidence (issue #5449 and
	// AppSync lifecycle metadata) and drops every other key, including any
	// future unreviewed provider field.
	attributeAllowlist *cloudInventoryAttributeAllowlist
	// resourceTypeAllowlists applies a narrower allowlist for selected resource
	// types so service-specific metadata does not become visible on other AWS
	// resources of the same fact kind.
	resourceTypeAllowlists map[string]cloudInventoryAttributeAllowlist
}

// cloudInventorySourceFactMappings is the closed set of provider inventory
// source fact kinds the shared admission path consumes. Adding a provider means
// adding its source fact kind both here and in the SQL allowlist so the two stay
// in lockstep.
var cloudInventorySourceFactMappings = map[string]cloudInventorySourceFactMapping{
	cloud.AWSResourceFactKind: {
		provider:           cloudinventory.ProviderAWS,
		resourceTypeKey:    "resource_type",
		accountIDKey:       "account_id",
		attributeAllowlist: &awsCloudInventoryAttributeAllowlist,
		resourceTypeAllowlists: map[string]cloudInventoryAttributeAllowlist{
			awsCloudInventoryAppSyncGraphQLAPIResourceType: awsCloudInventoryAppSyncGraphQLAPIAttributeAllowlist,
			awsCloudInventoryAMIResourceType:               awsCloudInventoryAMIAttributeAllowlist,
		},
	},
	cloud.GCPCloudResourceFactKind: {
		provider:           cloudinventory.ProviderGCP,
		resourceTypeKey:    "asset_type",
		accountIDKey:       "project_id",
		accountIDFallback:  gcpProjectIDFromFullResourceName,
		surfacesAttributes: true,
	},
	cloud.AzureCloudResourceFactKind: {
		provider:           cloudinventory.ProviderAzure,
		resourceTypeKey:    "resource_type",
		accountIDKey:       "subscription_id",
		attributeAllowlist: &azureCloudInventoryAttributeAllowlist,
	},
	cloud.CloudflareZoneFactKind:            {provider: cloudinventory.ProviderCloudflare, fixedResourceType: cloud.CloudflareZoneFactKind, accountIDKey: "account_id", attributeAllowlist: &cloudflareCloudInventoryAttributeAllowlist},
	cloud.CloudflareDNSRecordFactKind:       {provider: cloudinventory.ProviderCloudflare, fixedResourceType: cloud.CloudflareDNSRecordFactKind, accountIDKey: "account_id", attributeAllowlist: &cloudflareCloudInventoryAttributeAllowlist},
	cloud.CloudflareWAFRulesetFactKind:      {provider: cloudinventory.ProviderCloudflare, fixedResourceType: cloud.CloudflareWAFRulesetFactKind, accountIDKey: "account_id", attributeAllowlist: &cloudflareCloudInventoryAttributeAllowlist},
	cloud.CloudflareZeroTrustTunnelFactKind: {provider: cloudinventory.ProviderCloudflare, fixedResourceType: cloud.CloudflareZeroTrustTunnelFactKind, accountIDKey: "account_id", attributeAllowlist: &cloudflareCloudInventoryAttributeAllowlist},
	cloud.CloudflareAccessAppFactKind:       {provider: cloudinventory.ProviderCloudflare, fixedResourceType: cloud.CloudflareAccessAppFactKind, accountIDKey: "account_id", attributeAllowlist: &cloudflareCloudInventoryAttributeAllowlist},
	cloud.CloudflareLogpushJobFactKind:      {provider: cloudinventory.ProviderCloudflare, fixedResourceType: cloud.CloudflareLogpushJobFactKind, accountIDKey: "account_id", attributeAllowlist: &cloudflareCloudInventoryAttributeAllowlist},
}

// LoadCloudInventoryEvidence implements cloudinventory.CloudInventoryEvidenceLoader. It
// returns the provider cloud-inventory records in scope for the given
// generation, bound to scope_id and generation_id so a stale generation cannot
// leak rows into a newer admission.
func (l PostgresCloudInventoryEvidenceLoader) LoadCloudInventoryEvidence(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]cloudinventory.CloudInventoryRecord, error) {
	if l.DB == nil {
		return nil, fmt.Errorf("cloud inventory evidence database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" {
		return nil, fmt.Errorf("cloud inventory scope ID must not be blank")
	}
	if generationID == "" {
		return nil, fmt.Errorf("cloud inventory generation ID must not be blank")
	}

	rows, err := l.DB.QueryContext(ctx, ListCloudInventorySourceFactsForGenerationQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list cloud inventory source facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []cloudinventory.CloudInventoryRecord
	for rows.Next() {
		var factKind, rawIdentity string
		var payload []byte
		if err := rows.Scan(&factKind, &rawIdentity, &payload); err != nil {
			return nil, fmt.Errorf("scan cloud inventory source fact: %w", err)
		}
		record, ok := cloudInventoryRecordFromRow(factKind, rawIdentity, payload)
		if !ok {
			l.logSkippedRow(ctx, scopeID, generationID, factKind, rawIdentity)
			continue
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud inventory source facts: %w", err)
	}
	if l.IncludeTerraformStateEvidence || l.ConfigResolver != nil {
		var originErr error
		records, originErr = l.appendTerraformOriginEvidence(ctx, scopeID, generationID, records)
		if originErr != nil {
			return nil, originErr
		}
	}
	return records, nil
}

// cloudInventoryRecordFromRow maps one source-fact row into the shared admission
// record. The raw identity comes from the SQL COALESCE so the provider-specific
// key is already resolved; the resource type is read from the provider's own
// payload key. Rows with an unrecognized fact kind, a blank raw identity, or an
// undecodable payload are dropped so the admission path never receives evidence
// it cannot key.
func cloudInventoryRecordFromRow(
	factKind string,
	rawIdentity string,
	payload []byte,
) (cloudinventory.CloudInventoryRecord, bool) {
	mapping, ok := cloudInventorySourceFactMappings[factKind]
	if !ok {
		return cloudinventory.CloudInventoryRecord{}, false
	}
	rawIdentity = strings.TrimSpace(rawIdentity)
	if rawIdentity == "" {
		return cloudinventory.CloudInventoryRecord{}, false
	}

	// Decoded as an untyped map for resourceTypeKey and the attribute
	// allowlist/passthrough (no fixed required key set). account_id
	// resolution below is different: see cloudInventoryResolveAccountID.
	var decoded map[string]any
	if len(payload) > 0 {
		var err error
		decoded, err = payloadstore.UnmarshalFactPayload(payload)
		if err != nil {
			return cloudinventory.CloudInventoryRecord{}, false
		}
	}

	accountID, ok := cloudInventoryResolveAccountID(factKind, mapping, decoded)
	if !ok {
		return cloudinventory.CloudInventoryRecord{}, false
	}
	if accountID == "" && mapping.accountIDFallback != nil {
		accountID = mapping.accountIDFallback(rawIdentity)
	}

	resourceType := strings.TrimSpace(mapping.fixedResourceType)
	if resourceType == "" && mapping.resourceTypeKey != "" {
		resourceType = strings.TrimSpace(tfstate.CoerceJSONString(decoded[mapping.resourceTypeKey]))
	}
	return cloudinventory.CloudInventoryRecord{
		Provider:     mapping.provider,
		FactKind:     factKind,
		RawIdentity:  rawIdentity,
		ResourceType: resourceType,
		AccountID:    accountID,
		// The three inventory source fact kinds are provider control-plane
		// observations, so every loaded record is the observed evidence layer.
		// Declared and applied layers arrive from IaC/state source fact kinds in
		// a follow-up slice; the admission handler already keeps declared and
		// applied strictly above observed when those layers are wired.
		SourceLayer: cloudinventory.SourceLayerObserved,
		Attributes:  cloudInventoryRecordAttributes(mapping, decoded),
	}, true
}

// cloudInventoryRecordAttributes returns the bounded attributes map for one
// provider mapping. GCP's typed-depth payload is already vetted safe end to
// end, so it passes through boundedCloudInventoryAttributes unfiltered by key
// name. AWS and Azure resource facts carry a raw-locator attributes map the
// cloud inventory route must never surface, so they are reduced through the
// mapping's closed attributeAllowlist instead; a mapping with neither
// surfacesAttributes nor an allowlist yields nil regardless of payload.
func cloudInventoryRecordAttributes(mapping cloudInventorySourceFactMapping, decoded map[string]any) map[string]any {
	raw := decoded["attributes"]
	if mapping.surfacesAttributes {
		return boundedCloudInventoryAttributes(raw)
	}
	if allowlist, ok := mapping.resourceTypeAllowlists[strings.TrimSpace(tfstate.CoerceJSONString(decoded[mapping.resourceTypeKey]))]; ok {
		return allowlist.filter(raw)
	}
	if mapping.attributeAllowlist != nil {
		return mapping.attributeAllowlist.filter(raw)
	}
	return nil
}

// cloudInventoryAttributeAllowlist is a bounded, CLOSED per-provider allowlist
// of attribute keys the cloud inventory readback may surface. It exists
// because the AWS and Azure resource facts carry a raw provider-locator
// attributes map (cluster_arn, role_arn, network_interfaces, arm_resource_id,
// ...) that the route contract must never leak; only the keys explicitly
// named here survive, scoped to image/version deployed-code evidence (issue
// #5449 and the AppSync lifecycle summary). GCP does not use this type: its
// attributes map is already vetted safe and goes through
// boundedCloudInventoryAttributes as a raw passthrough.
type cloudInventoryAttributeAllowlist struct {
	// scalarKeys is the closed set of top-level scalar attribute keys kept
	// verbatim (via coerceJSONString) when the value is present and non-blank.
	scalarKeys map[string]struct{}
	// nestedArrayKeys maps a top-level array-of-object attribute key to the
	// closed set of sub-keys kept from each element. An element that is not a
	// JSON object, or whose every allowed sub-key is absent or blank, is
	// dropped; every non-allowlisted sub-key and top-level key is dropped.
	nestedArrayKeys map[string]map[string]struct{}
	// validatedScalarKeys maps a top-level attribute key to a structural
	// validator for its JSON string value. A validated key NEVER stringifies:
	// non-strings drop before the validator runs, which decides admit-or-drop
	// on the trimmed text (issue #9525 creator-controlled text).
	validatedScalarKeys map[string]func(string) (string, bool)
}

// filter reduces one provider's raw "attributes" payload value to this
// allowlist's closed key set: allowed top-level scalar keys with a non-blank
// value, allowed nested-array keys reduced element-by-element to their allowed
// sub-keys, and validated scalar keys admitted only by their structural
// validator. It caps the result at maxCloudInventoryAttributeKeys as defense
// in depth (the allowlist itself is already far smaller than the cap). A raw
// value that is not a JSON object, or a zero-value allowlist (no scalar,
// nested-array, or validated keys configured, e.g. Azure today), yields nil.
func (allow cloudInventoryAttributeAllowlist) filter(raw any) map[string]any {
	object, ok := raw.(map[string]any)
	if !ok || len(object) == 0 {
		return nil
	}
	// Most resources carry far fewer allowed attributes than the closed set.
	// Preallocating for every key grows the map's backing buckets even when
	// the source has only one or two kept fields.
	// Stage at most the existing cap of safe keys, then allocate the result
	// map for the number actually kept. The allowlist is larger than most
	// source payloads; allocating for every possible key penalizes sparse
	// records, while an unhinted map grows on the uncommon all-keys payload.
	type keptAttribute struct {
		key   string
		value any
	}
	var kept [maxCloudInventoryAttributeKeys]keptAttribute
	count := 0
	for key := range allow.scalarKeys {
		if count >= maxCloudInventoryAttributeKeys {
			break
		}
		value, present := object[key]
		if !present {
			continue
		}
		if scalar, ok := cloudInventoryAllowlistScalarString(value); ok {
			kept[count] = keptAttribute{key: key, value: scalar}
			count++
		}
	}
	for key, subKeys := range allow.nestedArrayKeys {
		if count >= maxCloudInventoryAttributeKeys {
			break
		}
		if filtered := filterCloudInventoryNestedArray(object[key], subKeys); len(filtered) > 0 {
			kept[count] = keptAttribute{key: key, value: filtered}
			count++
		}
	}
	for key, validate := range allow.validatedScalarKeys {
		if count >= maxCloudInventoryAttributeKeys {
			break
		}
		if validate == nil {
			continue
		}
		value, present := object[key]
		if !present {
			continue
		}
		text, ok := value.(string)
		if !ok {
			continue
		}
		if keptValue, ok := validate(text); ok {
			kept[count] = keptAttribute{key: key, value: keptValue}
			count++
		}
	}
	if count == 0 {
		return nil
	}
	out := make(map[string]any, count)
	for i := 0; i < count; i++ {
		out[kept[i].key] = kept[i].value
	}
	return out
}

// cloudInventoryAllowlistScalarString coerces an allowlisted attribute value
// to a non-blank string, but ONLY when the value is itself a JSON scalar
// (string, bool, float64, int64, int, or json.Number). A map[string]any or []any value is
// explicitly rejected (ok=false) rather than stringified: a malformed provider
// payload can put a nested object under an allowlisted key name (for example
// task_definition_arn), and coerceJSONString's fmt.Sprint fallback would print
// that object's Go-syntax representation -- including any raw provider key
// inside it (cluster_arn, role_arn, ...) -- defeating the allowlist entirely.
// It mirrors boundedCloudInventoryAttributes' drop-non-scalars discipline (no
// default/stringify branch) for exactly this reason. It differs deliberately in
// OUTPUT type: where the GCP raw passthrough returns a native bool/float64/
// int64/json.Number, this allowlist normalizes every scalar to its string form as an
// added defense layer. The current AWS image, version, patch, runtime, and
// nested container image values are strings; AppSync's api_key_count is a
// number that this helper intentionally returns as a string. Future admitted
// numeric or boolean values likewise surface as strings, not native JSON values.
func cloudInventoryAllowlistScalarString(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		s := strings.TrimSpace(v)
		return s, s != ""
	case bool, float64, int64, int, json.Number:
		s := strings.TrimSpace(tfstate.CoerceJSONString(v))
		return s, s != ""
	default:
		return "", false
	}
}

// filterCloudInventoryNestedArray reduces one nested array-of-object attribute
// value to the given closed sub-key set, keeping only non-blank SCALAR
// sub-values (via cloudInventoryAllowlistScalarString) from elements that
// decode as a JSON object. A raw value that is not a []any, an element that is
// not itself a JSON object, a sub-key whose value is a nested object/array, or
// an element with none of its allowlisted sub-keys present and non-blank, is
// dropped.
func filterCloudInventoryNestedArray(raw any, subKeys map[string]struct{}) []map[string]any {
	elements, ok := raw.([]any)
	if !ok || len(elements) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(elements))
	for _, element := range elements {
		item, ok := element.(map[string]any)
		if !ok {
			continue
		}
		kept := make(map[string]any, len(subKeys))
		for subKey := range subKeys {
			value, present := item[subKey]
			if !present {
				continue
			}
			if s, ok := cloudInventoryAllowlistScalarString(value); ok {
				kept[subKey] = s
			}
		}
		if len(kept) > 0 {
			out = append(out, kept)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// logSkippedRow records a bounded diagnostic for one source-fact row the loader
// dropped. The fact kind is a bounded enum and is safe to log; the raw identity
// is emitted through the redaction-aware resource attribute helper so a resource
// id, ARN, full resource name, or ARM id never lands in a structured log
// verbatim.
func (l PostgresCloudInventoryEvidenceLoader) logSkippedRow(
	ctx context.Context,
	scopeID string,
	generationID string,
	factKind string,
	rawIdentity string,
) {
	if l.Logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String(telemetry.LogKeyScopeID, scopeID),
		slog.String(telemetry.LogKeyGenerationID, generationID),
		slog.String(telemetry.LogKeyFailureClass, "cloud_inventory_source_fact_decode"),
		slog.String("fact_kind", factKind),
	}
	attrs = append(attrs, telemetry.SafeResourceLogAttrs(rawIdentity)...)
	l.Logger.LogAttrs(ctx, slog.LevelWarn, "cloud inventory evidence loader skipped source fact", attrs...)
}

// loadTerraformConfigByStateScope delegates to the shared aws/drift
// config-resolution engine.
func (l PostgresCloudInventoryEvidenceLoader) loadTerraformConfigByStateScope(ctx context.Context, matches map[string]reducertfstatecloud.ActiveStateARNMatch) (map[string]map[string]*cloudruntime.ResourceRow, error) {
	if l.ConfigResolver == nil {
		return nil, nil
	}
	driftLoader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: l.DB, ConfigResolver: l.ConfigResolver, OverlaidConfig: l.OverlaidConfig, Logger: l.Logger}
	return driftLoader.LoadTerraformConfigByStateScope(ctx, matches)
}
