// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"encoding/json"
	"strings"

	cloudruntime "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
	tfconfigstate "github.com/eshu-hq/eshu/go/internal/contract/drift/tf"
	"github.com/eshu-hq/eshu/go/internal/security/redact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// Payload decoding for the aws_cloud_runtime_drift join: turning a stored
// aws_resource or terraform_state_resource payload into a cloudruntime.ResourceRow.
// Split out of aws_cloud_runtime_drift_evidence.go when that file reached the
// repo's 500-line cap (#5859).

// AWSRuntimeResourceRowFromPayload decodes one stored aws_resource payload
// into a cloudruntime.ResourceRow.
func AWSRuntimeResourceRowFromPayload(scopeID string, payload []byte) (*cloudruntime.ResourceRow, bool) {
	var decoded struct {
		ARN          string         `json:"arn"`
		ResourceID   string         `json:"resource_id"`
		ResourceType string         `json:"resource_type"`
		Tags         map[string]any `json:"tags"`
		Attributes   map[string]any `json:"attributes"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &decoded); err != nil {
			return nil, false
		}
	}
	arn := strings.TrimSpace(decoded.ARN)
	if arn == "" {
		return nil, false
	}
	resourceType := strings.TrimSpace(decoded.ResourceType)
	row := &cloudruntime.ResourceRow{
		ARN:          arn,
		ResourceID:   strings.TrimSpace(decoded.ResourceID),
		ResourceType: resourceType,
		ScopeID:      strings.TrimSpace(scopeID),
		Tags:         CoerceStringTags(decoded.Tags),
	}
	CloudObservedValueAttributes(resourceType, decoded.Attributes).ApplyTo(row)
	return row, true
}

// Failure classes for a terraform_state_resource row awsRuntimeStateRowFromPayload
// refused. They are log labels, not finding kinds: the correlation outcome is the
// same for both (see the join-key comment in awsRuntimeStateRowFromPayload). The
// split exists so an operator can tell which one they are looking at.
const (
	// stateResourceDecodeFailure is ordinary malformed-payload noise: bad JSON,
	// a missing address, or a missing arn.
	stateResourceDecodeFailure = "state_resource_payload_decode"
	// stateResourceARNRedacted means the join key itself came back redacted, so
	// this deployment has no usable provider-schema bundle and EVERY declared
	// row under it is dropping out of the join. The action is to fix the bundle,
	// not to investigate one payload (#5859, #5870).
	stateResourceARNRedacted = "state_resource_arn_redacted"
)

// AWSRuntimeStateRowFromPayload decodes one terraform_state_resource payload
// into a cloudruntime.ResourceRow. On failure it returns (nil, false,
// failureClass) so the caller can log why without re-unmarshaling the payload
// it already decoded: in the broken-provider-schema-bundle case (#5859,
// #5870) EVERY state row takes this branch, so a second json.Unmarshal here
// would be the hot path of the degraded run, not a rare fallback. failureClass
// is meaningless when ok is true.
func AWSRuntimeStateRowFromPayload(scopeID, address string, payload []byte) (row *cloudruntime.ResourceRow, ok bool, failureClass string) {
	var decoded struct {
		Address    string         `json:"address"`
		Type       string         `json:"type"`
		Attributes map[string]any `json:"attributes"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &decoded); err != nil {
			return nil, false, stateResourceDecodeFailure
		}
	}
	if decoded.Address != "" {
		address = decoded.Address
	}
	address = strings.TrimSpace(address)
	// "arn" is the join key, not a value, so a redacted one is rejected rather
	// than carried.
	//
	// Until #5870, LoadPackagedSchemaResolver returned (nil, nil) when no
	// provider-schema bundle parsed, and schemaTrust answers SchemaUnknown for
	// every attribute against a nil resolver, so the state parser
	// fail-closed-redacted "arn" along with everything else. That constructor
	// now fails the collector's startup instead, so it is no longer a source of
	// a nil resolver.
	//
	// This guard is NOT reachable through the only production caller, and the
	// earlier version of this comment was wrong to imply otherwise (#6017
	// review).
	//
	// ListActiveStateResourcesForAWSARNsQuery inner-joins
	// aws_arn.arn = fact.payload->'attributes'->>'arn' against ARNs already
	// loaded from the AWS generation. A redaction marker renders as JSON text
	// that cannot equal a real ARN, so a state row with a redacted "arn" is
	// dropped by that join and never reaches this decode. It never becomes a
	// stateByARN key, and state_resource_arn_redacted cannot fire from that
	// path.
	//
	// So the production consequence of a redacted "arn" is quieter than a
	// garbage key: the state row is simply never loaded, the AWS resource finds
	// no state to compare against, and it classifies orphaned_cloud_resource
	// with nothing anywhere naming redaction as the cause. That is precisely
	// why #5870 fails the collector at startup instead — by the time a redacted
	// join key reaches SQL there is no longer anywhere to catch it.
	//
	// The check is kept as defense in depth for a future caller that loads
	// state rows WITHOUT pre-filtering on a real ARN; such a caller would reach
	// this decode, and rejecting is right there because coerceJSONString renders
	// the marker map through fmt.Sprint into a NON-EMPTY string that would
	// satisfy the emptiness guard below. Whether the collector should
	// fail-closed-redact an identity anchor at all is the upstream policy
	// question, and stays open on #5870.
	if redact.IsRedactedValue(decoded.Attributes["arn"]) {
		return nil, false, stateResourceARNRedacted
	}
	arn := strings.TrimSpace(tfstate.CoerceJSONString(decoded.Attributes["arn"]))
	if address == "" || arn == "" {
		return nil, false, stateResourceDecodeFailure
	}
	resourceType := strings.TrimSpace(decoded.Type)
	resourceID, _ := comparableScalarAttr(decoded.Attributes, "id")
	stateRow := &cloudruntime.ResourceRow{
		ARN:          arn,
		ResourceID:   resourceID,
		Address:      address,
		ResourceType: resourceType,
		ScopeID:      strings.TrimSpace(scopeID),
	}
	StateDeclaredValueAttributes(resourceType, decoded.Attributes).ApplyTo(stateRow)
	return stateRow, true, ""
}

var launchTemplateObservedScalarKeys = []string{
	"default_version_number",
	"latest_version_number",
	"default_version",
	"latest_version",
	"ami_id",
	"ami_creation_date",
	"ami_critical_cve_count",
	"git_repo_url",
	"git_repo_id",
}

func launchTemplateObservedDecode(attributes map[string]any) ValueAttributeDecode {
	nested, _ := attributes["attributes"].(map[string]any)
	out := make(map[string]string)
	for _, key := range launchTemplateObservedScalarKeys {
		if val, degraded := comparableScalarAttr(attributes, key); !degraded && val != "" {
			out[key] = val
			continue
		}
		if len(nested) > 0 {
			if val, degraded := comparableScalarAttr(nested, key); !degraded && val != "" {
				out[key] = val
			}
		}
	}
	if versionsJSON, ok := encodeLaunchTemplateVersionsAttr(attributes, nested); ok {
		out["launch_template_versions"] = versionsJSON
	}
	if len(out) == 0 {
		return ValueAttributeDecode{}
	}
	return ValueAttributeDecode{Attributes: out}
}

func encodeLaunchTemplateVersionsAttr(attributes, nested map[string]any) (string, bool) {
	raw, exists := attributes["launch_template_versions"]
	if !exists && len(nested) > 0 {
		raw, exists = nested["launch_template_versions"]
	}
	if !exists || raw == nil || redactedAnywhere(raw) {
		return "", false
	}
	switch typed := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		return trimmed, trimmed != ""
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return "", false
		}
		return string(encoded), true
	}
}

func launchTemplateStateDecode(attributes map[string]any) ValueAttributeDecode {
	attrs, _ := comparableScalarAttrSet(attributes, nil, "git_repo_url", "git_repo_id")
	if len(attrs) == 0 {
		return ValueAttributeDecode{}
	}
	return ValueAttributeDecode{Attributes: attrs}
}

// CoerceStringTags normalizes raw provider tags or labels into string
// values, dropping non-string entries. Both the AWS and multi-cloud loaders
// share it so provider tag evidence is coerced identically on every path.
func CoerceStringTags(tags map[string]any) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	out := make(map[string]string, len(tags))
	for key, value := range tags {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		out[key] = tfstate.CoerceJSONString(value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ConfigRowFromExternalModuleResolution builds the config ResourceRow for a
// state resource whose module call resolves externally: the declaration the
// anchor commit carries at the resolution path, marked with its module
// backing so ambiguous declarations fold identically on every consumer.
func ConfigRowFromExternalModuleResolution(anchor tfstatebackend.CommitAnchor, stateResourceType string, res tfstate.ExternalModuleStateResolution) *cloudruntime.ResourceRow {
	backing := &cloudruntime.ModuleBacking{
		ModuleAddress: res.ModuleAddress, ModuleSource: res.ModuleSource, Classification: res.Classification,
		ModuleUID: res.ModuleUID, ResolvedResourceRepoID: res.ResolvedResourceRepoID, Ambiguous: res.Ambiguous,
	}
	if res.ResolvedResourceAddr != "" {
		attrs := map[string]string(nil)
		if repoID := strings.TrimSpace(res.ResolvedResourceRepoID); repoID != "" {
			attrs = map[string]string{"git_repo_id": repoID}
		}
		return &cloudruntime.ResourceRow{Address: res.ResolvedResourceAddr, ResourceType: res.ResolvedResourceType, ScopeID: res.ResolvedResourceScope, Attributes: attrs, ModuleBacking: backing}
	}
	return &cloudruntime.ResourceRow{Address: res.ModuleAddress, ResourceType: stateResourceType, ScopeID: anchor.ScopeID, Attributes: configRowAttributesFromAnchor(anchor), ModuleBacking: backing}
}

func configRowAttributesFromAnchor(anchor tfstatebackend.CommitAnchor) map[string]string {
	repoID := strings.TrimSpace(anchor.RepoID)
	if repoID == "" {
		return nil
	}
	return map[string]string{"git_repo_id": repoID}
}

// batchAWSRuntimeDriftConfigResolver optionally resolves every state
// snapshot backend anchor in one call. Loaders assert it so test stubs
// implementing only the singular resolver keep compiling unchanged.
type batchAWSRuntimeDriftConfigResolver interface {
	ResolveConfigCommitsForBackends(
		ctx context.Context,
		keys []tfstatebackend.BackendLocatorKey,
	) (map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution, error)
}

// awsConfigCacheKey identifies one raw repo config read shared by every
// state scope anchored at the same config snapshot.
type awsConfigCacheKey struct {
	scopeID  string
	commitID string
}

// awsCachedConfigBundle holds one raw config read: the master address map
// (never mutated after build) plus raw module entries so each state scope
// derives fresh rows and stack-scoped external modules without aliasing.
type awsCachedConfigBundle struct {
	byAddress map[string]*tfconfigstate.ResourceRow
	entries   tfstate.ModuleCallEntries
}

// awsConfigLoadState carries per-run batching state for
// LoadConfigByStateScope: preloaded backend anchors and raw config bundles.
type awsConfigLoadState struct {
	preloaded map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution
	bundles   map[awsConfigCacheKey]awsCachedConfigBundle
}

// LoadConfigBundleForAnchor loads config rows for one anchor without
// per-run caching. Exported because the root drift-overlay proofs pin the
// loader-to-overlay contract through it; the cached variant stays private.
func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) LoadConfigBundleForAnchor(
	ctx context.Context,
	anchor tfstatebackend.CommitAnchor,
) (AWSRuntimeConfigRows, error) {
	return l.loadConfigBundleForAnchorWithState(ctx, anchor, nil)
}

// loadConfigBundleForAnchorWithState builds fresh per-state-scope config
// rows from the cached raw bundle for anchor's (scope, commit), loading the
// raw bundle once per distinct snapshot within a drift run.
func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) loadConfigBundleForAnchorWithState(
	ctx context.Context,
	anchor tfstatebackend.CommitAnchor,
	state *awsConfigLoadState,
) (AWSRuntimeConfigRows, error) {
	key := awsConfigCacheKey{scopeID: anchor.ScopeID, commitID: anchor.CommitID}
	bundle, cached := awsCachedConfigBundle{}, false
	if state != nil {
		bundle, cached = state.bundles[key]
	}
	if !cached {
		var err error
		bundle, err = l.loadRawConfigBundle(ctx, anchor)
		if err != nil {
			return AWSRuntimeConfigRows{}, err
		}
		if state != nil {
			if state.bundles == nil {
				state.bundles = map[awsConfigCacheKey]awsCachedConfigBundle{}
			}
			state.bundles[key] = bundle
		}
	}
	out := make(map[string]*cloudruntime.ResourceRow, len(bundle.byAddress))
	for address, row := range bundle.byAddress {
		out[address] = &cloudruntime.ResourceRow{Address: row.Address, ResourceType: row.ResourceType, ScopeID: anchor.ScopeID, Attributes: configRowAttributesFromAnchor(anchor)}
	}
	externalCalls := bundle.entries.ExternalModulesForStack(ctx, anchor.RepoID, anchor.BackendRelativePath)
	return AWSRuntimeConfigRows{ByAddress: out, ExternalModules: tfstate.ExternalModuleCallsByAddress(externalCalls), Anchor: anchor}, nil
}

// loadRawConfigBundle performs the single raw config read for one anchor
// snapshot through the delta overlay when wired, else the pinned read.
func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) loadRawConfigBundle(
	ctx context.Context,
	anchor tfstatebackend.CommitAnchor,
) (awsCachedConfigBundle, error) {
	if l.OverlaidConfig != nil {
		overlaid, err := l.OverlaidConfig(ctx, anchor.ScopeID, anchor.CommitID)
		if err != nil {
			return awsCachedConfigBundle{}, err
		}
		return awsCachedConfigBundle{byAddress: overlaid.ConfigByAddress(), entries: overlaid.ModuleCallEntries()}, nil
	}
	loader := tfstate.PostgresDriftEvidenceLoader{DB: l.DB, Logger: l.Logger, Instruments: l.Instruments}
	entries, err := loader.LoadModuleCallEntriesForCommit(ctx, anchor.ScopeID, anchor.CommitID)
	if err != nil {
		return awsCachedConfigBundle{}, err
	}
	prefixMap, confidenceMap := entries.PrefixMaps(ctx, loader.UnresolvedRecorder())
	configRows, err := loader.LoadConfigByAddress(ctx, anchor.ScopeID, anchor.CommitID, prefixMap, confidenceMap)
	if err != nil {
		return awsCachedConfigBundle{}, err
	}
	return awsCachedConfigBundle{byAddress: configRows, entries: entries}, nil
}

// ParseStateSnapshotScope splits a state_snapshot scope ID into its backend
// kind and locator hash. It reports false for any scope that is not a state
// snapshot scope.
func ParseStateSnapshotScope(scopeID string) (backendKind, locatorHash string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(scopeID), "state_snapshot:")
	if !ok {
		return "", "", false
	}
	backendKind, locatorHash, ok = strings.Cut(rest, ":")
	backendKind = strings.TrimSpace(backendKind)
	locatorHash = strings.TrimSpace(locatorHash)
	return backendKind, locatorHash, ok && backendKind != "" && locatorHash != ""
}
