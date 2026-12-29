// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"go.opentelemetry.io/otel/trace"

	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	cloudruntime "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// AWSCloudRuntimeDriftConfigResolver resolves a Terraform state backend to the
// latest config commit that owns it.
type AWSCloudRuntimeDriftConfigResolver interface {
	ResolveConfigCommitForBackend(
		ctx context.Context,
		backendKind string,
		locatorHash string,
	) (tfstatebackend.CommitAnchor, error)
}

// PostgresAWSCloudRuntimeDriftEvidenceLoader builds the ARN-keyed join for the
// aws_cloud_runtime_drift reducer domain. It loads AWS resources from one AWS
// generation, active Terraform-state rows for only those ARNs, and config rows
// from the resolved backend owner when Eshu can prove one.
type PostgresAWSCloudRuntimeDriftEvidenceLoader struct {
	DB db.Queryer
	// ConfigResolver anchors a state_snapshot:* scope to the owning repo
	// snapshot. Nil or unresolved ownership suppresses unmanaged findings for
	// state-backed resources because absence of config is not proven.
	ConfigResolver AWSCloudRuntimeDriftConfigResolver
	// OverlaidConfig, when non-nil, loads the anchor's config through the
	// delta overlay instead of the pinned generation read, so the config
	// matches the overlaid anchor on delta-active scopes. A nil seam keeps
	// the pinned read.
	OverlaidConfig func(ctx context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error)
	Tracer         trace.Tracer
	Logger         *slog.Logger
	// Instruments is passed into the Terraform config loader so reused
	// module-prefix joining preserves unresolved-module observability.
	Instruments *telemetry.Instruments
}

// Read labels for the drift evidence statements: the closed value set of
// db.query.summary on their postgres.query spans, so a slow
// reducer.aws_runtime_drift_evidence_load span names which statement held it
// (#7666).
const (
	awsRuntimeDriftResourcesRead        = "aws_runtime_drift_resources"
	awsRuntimeDriftActiveStateByARNRead = "aws_runtime_drift_active_state_by_arn"
)

type awsRuntimeStateResourceRow struct {
	scopeID      string
	generationID string
	resource     *cloudruntime.ResourceRow
}

// LoadAWSCloudRuntimeDriftEvidence implements awscloud.AWSCloudRuntimeDriftEvidenceLoader.
func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) LoadAWSCloudRuntimeDriftEvidence(ctx context.Context, scopeID, generationID string) ([]cloudruntime.AddressedRow, error) {
	if l.DB == nil {
		return nil, fmt.Errorf("aws cloud runtime drift evidence database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" {
		return nil, fmt.Errorf("aws scope ID must not be blank")
	}
	if generationID == "" {
		return nil, fmt.Errorf("aws generation ID must not be blank")
	}

	if l.Tracer != nil {
		var span trace.Span
		ctx, span = l.Tracer.Start(ctx, telemetry.SpanReducerAWSRuntimeDriftEvidenceLoad)
		defer span.End()
	}

	cloudByARN, arns, err := l.loadAWSRuntimeResources(ctx, scopeID, generationID)
	if err != nil {
		return nil, err
	}
	if len(arns) == 0 {
		return nil, nil
	}

	stateByARN, err := l.loadActiveStateResourcesByARN(ctx, scopeID, generationID, arns)
	if err != nil {
		return nil, err
	}
	configByStateScope, err := l.loadConfigByStateScope(ctx, stateByARN)
	if err != nil {
		return nil, err
	}

	rows := make([]cloudruntime.AddressedRow, 0, len(arns))
	for _, arn := range arns {
		row := cloudruntime.AddressedRow{
			ARN:          arn,
			ResourceType: cloudByARN[arn].ResourceType,
			Cloud:        cloudByARN[arn],
		}
		for _, stateRow := range stateByARN[arn] {
			if row.State == nil {
				row.State = stateRow.resource
			}
			if awsRuntimeHasConflictingStateRows(stateByARN[arn]) {
				row.FindingKind = cloudruntime.FindingKindAmbiguousCloudResource
				row.ManagementStatus = cloudruntime.ManagementStatusAmbiguous
				row.MissingEvidence = append(row.MissingEvidence, "single_terraform_state_owner")
				row.WarningFlags = append(row.WarningFlags, "ambiguous_terraform_state_owner")
				continue
			}
			config, ok := configByStateScope[stateRow.scopeID]
			if !ok {
				continue
			}
			if config.ownerIssue != "" {
				status, missing, warning := awsRuntimeOwnerIssueMetadata(config.ownerIssue)
				row.FindingKind = config.ownerIssue
				row.ManagementStatus = status
				row.MissingEvidence = append(row.MissingEvidence, missing)
				row.WarningFlags = append(row.WarningFlags, warning)
				continue
			}
			if configRow := config.byAddress[stateRow.resource.Address]; configRow != nil {
				row.Config = configRow
				if configRow.ModuleBacking != nil && configRow.ModuleBacking.Ambiguous {
					row.FindingKind = cloudruntime.FindingKindAmbiguousCloudResource
					row.ManagementStatus = cloudruntime.ManagementStatusAmbiguous
					row.MissingEvidence = append(row.MissingEvidence, "single_terraform_module_declaration")
					row.WarningFlags = append(row.WarningFlags, "ambiguous_terraform_module_call")
				}
			}
		}
		row.WarningFlags = append(row.WarningFlags, containerImagesTruncatedWarning(row.Cloud, row.State)...)
		row.WarningFlags = append(row.WarningFlags, containerImagesUnreadableWarning(row.Cloud, row.State)...)
		rows = append(rows, row)
	}
	return rows, nil
}

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) loadAWSRuntimeResources(ctx context.Context, scopeID, generationID string) (map[string]*cloudruntime.ResourceRow, []string, error) {
	rows, err := l.DB.QueryContext(db.WithQuerySummary(ctx, awsRuntimeDriftResourcesRead), listAWSCloudRuntimeResourcesForGenerationQuery, scopeID, generationID)
	if err != nil {
		return nil, nil, fmt.Errorf("list aws runtime resources: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]*cloudruntime.ResourceRow{}
	for rows.Next() {
		var arn string
		var payload []byte
		if err := rows.Scan(&arn, &payload); err != nil {
			return nil, nil, fmt.Errorf("scan aws runtime resource: %w", err)
		}
		row, ok := awsRuntimeResourceRowFromPayload(scopeID, payload)
		if !ok {
			l.logDecodeFailure(ctx, scopeID, generationID, arn, "aws_resource_payload_decode")
			continue
		}
		if _, exists := out[row.ARN]; !exists {
			out[row.ARN] = row
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate aws runtime resources: %w", err)
	}
	arns := make([]string, 0, len(out))
	for arn := range out {
		arns = append(arns, arn)
	}
	sort.Strings(arns)
	return out, arns, nil
}

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) loadActiveStateResourcesByARN(ctx context.Context, awsScopeID, awsGenerationID string, arns []string) (map[string][]awsRuntimeStateResourceRow, error) {
	encoded, err := json.Marshal(arns)
	if err != nil {
		return nil, fmt.Errorf("marshal aws arn allowlist: %w", err)
	}
	rows, err := l.DB.QueryContext(db.WithQuerySummary(ctx, awsRuntimeDriftActiveStateByARNRead), listActiveStateResourcesForAWSARNsQuery, awsScopeID, awsGenerationID, string(encoded))
	if err != nil {
		return nil, fmt.Errorf("list active terraform state resources for aws arns: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string][]awsRuntimeStateResourceRow{}
	for rows.Next() {
		var scopeID, generationID, address string
		var payload []byte
		if err := rows.Scan(&scopeID, &generationID, &address, &payload); err != nil {
			return nil, fmt.Errorf("scan active terraform state resource for aws arn: %w", err)
		}
		resource, ok, failureClass := awsRuntimeStateRowFromPayload(scopeID, address, payload)
		if !ok {
			// A redacted join key drops rows out of the join (#5859, #5870); failureClass
			// reuses the decode above without double-unmarshaling.
			l.logDecodeFailure(ctx, scopeID, generationID, address, failureClass)
			continue
		}
		out[resource.ARN] = append(out[resource.ARN], awsRuntimeStateResourceRow{
			scopeID:      strings.TrimSpace(scopeID),
			generationID: strings.TrimSpace(generationID),
			resource:     resource,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active terraform state resources for aws arns: %w", err)
	}
	return out, nil
}

type awsRuntimeConfigRows struct {
	byAddress       map[string]*cloudruntime.ResourceRow
	externalModules map[string]tfstate.ExternalModuleCall
	anchor          tfstatebackend.CommitAnchor
	ownerIssue      cloudruntime.FindingKind
}

// maxConfigAnchorReanchors allows two re-anchors after the initial load (#11052).
const maxConfigAnchorReanchors = 2

// resolveConfigRowsForStateScope loads one state_snapshot scope's config rows,
// re-anchoring when the anchor raced a generation activation (#11052). Scopes
// without a provable single owner report ownerIssue instead of rows.
func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) resolveConfigRowsForStateScope(ctx context.Context, stateScopeID string) (awsRuntimeConfigRows, error) {
	return l.resolveConfigRowsForStateScopeWithState(ctx, stateScopeID, nil)
}

// resolveConfigRowsForStateScopeWithState is resolveConfigRowsForStateScope
// with per-run batching state: the first attempt reuses the preloaded batch
// anchor (zero extra resolver calls) and every attempt reuses cached raw
// config bundles; re-anchor retries resolve singularly.
func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) resolveConfigRowsForStateScopeWithState(ctx context.Context, stateScopeID string, loadState *awsConfigLoadState) (awsRuntimeConfigRows, error) {
	backendKind, locatorHash, ok := parseStateSnapshotScope(stateScopeID)
	if !ok || l.ConfigResolver == nil {
		return awsRuntimeConfigRows{ownerIssue: cloudruntime.FindingKindUnknownCloudResource}, nil
	}
	locatorKey := tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}
	var prevScopeID, prevCommitID string
	for attempt := 0; ; attempt++ {
		var anchor tfstatebackend.CommitAnchor
		var err error
		preloaded, hasPreloaded := tfstatebackend.BackendCommitResolution{}, false
		if attempt == 0 && loadState != nil {
			preloaded, hasPreloaded = loadState.preloaded[locatorKey]
		}
		if hasPreloaded {
			anchor, err = preloaded.Anchor, preloaded.Err
		} else {
			anchor, err = l.ConfigResolver.ResolveConfigCommitForBackend(ctx, backendKind, locatorHash)
		}
		switch {
		case errors.Is(err, tfstatebackend.ErrAmbiguousBackendOwner):
			return awsRuntimeConfigRows{ownerIssue: cloudruntime.FindingKindAmbiguousCloudResource}, nil
		case errors.Is(err, tfstatebackend.ErrNoConfigRepoOwnsBackend):
			return awsRuntimeConfigRows{ownerIssue: cloudruntime.FindingKindUnknownCloudResource}, nil
		case err != nil:
			return awsRuntimeConfigRows{}, fmt.Errorf("resolve drift evidence config owner: %w", err)
		}
		var configRows awsRuntimeConfigRows
		if loadState == nil {
			configRows, err = l.loadConfigBundleForAnchor(ctx, anchor)
		} else {
			configRows, err = l.loadConfigBundleForAnchorWithState(ctx, anchor, loadState)
		}
		if err == nil {
			if attempt > 0 && l.Logger != nil {
				l.Logger.LogAttrs(ctx, slog.LevelInfo, "drift evidence config re-anchor recovered", slog.String(telemetry.LogKeyScopeID, anchor.ScopeID), slog.String(telemetry.LogKeyGenerationID, anchor.CommitID), slog.Int("reanchor_attempt", attempt), slog.String(telemetry.LogKeyFailureClass, TerraformDriftOverlayGenerationMismatchFailureClass))
			}
			return configRows, nil
		}
		var mismatch *DriftConfigGenerationMismatchError
		if !errors.As(err, &mismatch) {
			return awsRuntimeConfigRows{}, err
		}
		if attempt >= maxConfigAnchorReanchors {
			if l.Logger != nil {
				l.Logger.LogAttrs(ctx, slog.LevelWarn, "drift evidence config re-anchor exhausted", slog.String(telemetry.LogKeyScopeID, mismatch.ScopeID), slog.String("anchor_generation_id", mismatch.AnchorGeneration), slog.String("active_generation_id", mismatch.ActiveGeneration), slog.Int("reanchor_attempts", attempt), slog.String(telemetry.LogKeyFailureClass, TerraformDriftOverlayGenerationMismatchFailureClass))
			}
			return awsRuntimeConfigRows{}, err
		}
		if attempt > 0 && anchor.ScopeID == prevScopeID && anchor.CommitID == prevCommitID {
			if l.Logger != nil {
				l.Logger.LogAttrs(ctx, slog.LevelWarn, "drift evidence config re-anchor persistent mismatch", slog.String(telemetry.LogKeyScopeID, mismatch.ScopeID), slog.String("anchor_generation_id", mismatch.AnchorGeneration), slog.String("active_generation_id", mismatch.ActiveGeneration), slog.Int("reanchor_attempt", attempt), slog.String(telemetry.LogKeyFailureClass, TerraformDriftOverlayGenerationMismatchFailureClass))
			}
			return awsRuntimeConfigRows{}, err
		}
		if l.Logger != nil {
			l.Logger.LogAttrs(ctx, slog.LevelWarn, "drift evidence config re-anchor retry", slog.String(telemetry.LogKeyScopeID, mismatch.ScopeID), slog.String("anchor_generation_id", mismatch.AnchorGeneration), slog.String("active_generation_id", mismatch.ActiveGeneration), slog.Int("reanchor_attempt", attempt+1), slog.String(telemetry.LogKeyFailureClass, TerraformDriftOverlayGenerationMismatchFailureClass))
		}
		prevScopeID, prevCommitID = anchor.ScopeID, anchor.CommitID
	}
}

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) loadConfigByStateScope(ctx context.Context, stateByARN map[string][]awsRuntimeStateResourceRow) (map[string]awsRuntimeConfigRows, error) {
	scopeSet := map[string]struct{}{}
	for _, stateRows := range stateByARN {
		for _, stateRow := range stateRows {
			scopeSet[stateRow.scopeID] = struct{}{}
		}
	}
	sortedScopes := make([]string, 0, len(scopeSet))
	for scopeID := range scopeSet {
		sortedScopes = append(sortedScopes, scopeID)
	}
	sort.Strings(sortedScopes)
	loadState := &awsConfigLoadState{bundles: map[awsConfigCacheKey]awsCachedConfigBundle{}}
	if batchResolver, isBatch := l.ConfigResolver.(batchAWSRuntimeDriftConfigResolver); isBatch {
		seenKeys := map[tfstatebackend.BackendLocatorKey]struct{}{}
		var keys []tfstatebackend.BackendLocatorKey
		for _, scopeID := range sortedScopes {
			backendKind, locatorHash, valid := parseStateSnapshotScope(scopeID)
			if !valid {
				continue
			}
			key := tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}
			if _, dup := seenKeys[key]; dup {
				continue
			}
			seenKeys[key] = struct{}{}
			keys = append(keys, key)
		}
		if len(keys) > 0 {
			preloaded, err := batchResolver.ResolveConfigCommitsForBackends(ctx, keys)
			if err != nil {
				return nil, fmt.Errorf("resolve drift evidence config owner: %w", err)
			}
			loadState.preloaded = preloaded
		}
	}
	out := make(map[string]awsRuntimeConfigRows, len(sortedScopes))
	for _, scopeID := range sortedScopes {
		config, err := l.resolveConfigRowsForStateScopeWithState(ctx, scopeID, loadState)
		if err != nil {
			return nil, err
		}
		out[scopeID] = config
	}
	if err := l.attachModuleBackedConfigRows(ctx, stateByARN, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) attachModuleBackedConfigRows(ctx context.Context, stateByARN map[string][]awsRuntimeStateResourceRow, configByStateScope map[string]awsRuntimeConfigRows) error {
	extResolver := &tfstate.ExternalModuleStateResolver{
		Loader:         tfstate.PostgresDriftEvidenceLoader{DB: l.DB, Logger: l.Logger, Instruments: l.Instruments},
		OverlaidConfig: l.secondaryModuleOverlaidConfig(),
	}
	for _, stateRows := range stateByARN {
		for _, stateRow := range stateRows {
			config, ok := configByStateScope[stateRow.scopeID]
			if !ok || config.ownerIssue != "" || stateRow.resource == nil || config.byAddress[stateRow.resource.Address] != nil {
				continue
			}
			addr := stateRow.resource.Address
			if unindexed, ok := tfstate.UnindexedResourceAddress(addr); ok && config.byAddress[unindexed] != nil {
				config.byAddress[addr] = config.byAddress[unindexed]
				continue
			}
			res, err := extResolver.Resolve(ctx, addr, config.externalModules)
			if err != nil {
				return err
			}
			if res.Matched {
				config.byAddress[addr] = configRowFromExternalModuleResolution(config.anchor, stateRow.resource.ResourceType, res)
			}
		}
	}
	return nil
}

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) secondaryModuleOverlaidConfig() func(ctx context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
	if l.OverlaidConfig == nil {
		return nil
	}
	return func(ctx context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
		overlaid, err := l.OverlaidConfig(ctx, scopeID, generationID)
		if err == nil {
			return overlaid, nil
		}
		var mismatch *DriftConfigGenerationMismatchError
		if !errors.As(err, &mismatch) {
			return tfstate.OverlaidConfig{}, err
		}
		if activeGen := strings.TrimSpace(mismatch.ActiveGeneration); activeGen != "" && activeGen != generationID {
			retried, retryErr := l.OverlaidConfig(ctx, scopeID, activeGen)
			if retryErr == nil {
				return retried, nil
			}
			if !errors.As(retryErr, &mismatch) {
				return tfstate.OverlaidConfig{}, retryErr
			}
		}
		if l.Logger != nil {
			l.Logger.LogAttrs(ctx, slog.LevelWarn, "secondary external git module config generation mismatch; falling back to owning module declaration", slog.String(telemetry.LogKeyScopeID, mismatch.ScopeID), slog.String("anchor_generation_id", mismatch.AnchorGeneration), slog.String("active_generation_id", mismatch.ActiveGeneration), slog.String(telemetry.LogKeyFailureClass, TerraformDriftOverlayGenerationMismatchFailureClass))
		}
		return tfstate.OverlaidConfig{}, tfstate.ErrSecondaryModuleGenerationMismatch
	}
}

func awsRuntimeHasConflictingStateRows(rows []awsRuntimeStateResourceRow) bool {
	if len(rows) < 2 {
		return false
	}
	first := awsRuntimeStateConflictKey(rows[0])
	for _, row := range rows[1:] {
		if awsRuntimeStateConflictKey(row) != first {
			return true
		}
	}
	return false
}

func awsRuntimeStateConflictKey(row awsRuntimeStateResourceRow) string {
	return strings.TrimSpace(row.scopeID) + "\x00" + strings.TrimSpace(row.generationID) + "\x00" + strings.TrimSpace(row.resource.Address)
}

func awsRuntimeOwnerIssueMetadata(kind cloudruntime.FindingKind) (status, missing, warning string) {
	switch kind {
	case cloudruntime.FindingKindAmbiguousCloudResource:
		return cloudruntime.ManagementStatusAmbiguous, "single_terraform_config_owner", "ambiguous_terraform_backend_owner"
	case cloudruntime.FindingKindUnknownCloudResource:
		return cloudruntime.ManagementStatusUnknown, "terraform_config_owner", "unresolved_terraform_backend_owner"
	default:
		return "", "", ""
	}
}

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) logDecodeFailure(ctx context.Context, scopeID, generationID, identity, failureClass string) {
	if l.Logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String(telemetry.LogKeyScopeID, scopeID),
		slog.String(telemetry.LogKeyGenerationID, generationID),
		slog.String(telemetry.LogKeyFailureClass, failureClass),
	}
	attrs = append(attrs, telemetry.SafeResourceLogAttrs(identity)...)
	l.Logger.LogAttrs(ctx, slog.LevelWarn, "aws runtime drift evidence loader skipped resource", attrs...)
}

func (l PostgresCloudInventoryEvidenceLoader) loadTerraformConfigByStateScope(ctx context.Context, matches map[string]reducertfstatecloud.ActiveStateARNMatch) (map[string]map[string]*cloudruntime.ResourceRow, error) {
	if l.ConfigResolver == nil {
		return nil, nil
	}
	driftLoader := PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: l.DB, ConfigResolver: l.ConfigResolver, OverlaidConfig: l.OverlaidConfig, Logger: l.Logger}
	out := make(map[string]map[string]*cloudruntime.ResourceRow, len(matches))
	seenScopes := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		if _, seen := seenScopes[match.StateScopeID]; seen {
			continue
		}
		seenScopes[match.StateScopeID] = struct{}{}
		config, err := driftLoader.resolveConfigRowsForStateScope(ctx, match.StateScopeID)
		if err != nil {
			return nil, err
		}
		if config.ownerIssue != "" {
			continue
		}
		out[match.StateScopeID] = config.byAddress
	}
	return out, nil
}
