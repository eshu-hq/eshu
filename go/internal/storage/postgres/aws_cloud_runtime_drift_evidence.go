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

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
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
	backendKind, locatorHash, ok := parseStateSnapshotScope(stateScopeID)
	if !ok || l.ConfigResolver == nil {
		return awsRuntimeConfigRows{ownerIssue: cloudruntime.FindingKindUnknownCloudResource}, nil
	}
	var prevScopeID, prevCommitID string
	for attempt := 0; ; attempt++ {
		anchor, err := l.ConfigResolver.ResolveConfigCommitForBackend(ctx, backendKind, locatorHash)
		switch {
		case errors.Is(err, tfstatebackend.ErrAmbiguousBackendOwner):
			return awsRuntimeConfigRows{ownerIssue: cloudruntime.FindingKindAmbiguousCloudResource}, nil
		case errors.Is(err, tfstatebackend.ErrNoConfigRepoOwnsBackend):
			return awsRuntimeConfigRows{ownerIssue: cloudruntime.FindingKindUnknownCloudResource}, nil
		case err != nil:
			return awsRuntimeConfigRows{}, fmt.Errorf("resolve drift evidence config owner: %w", err)
		}
		configRows, err := l.loadConfigBundleForAnchor(ctx, anchor)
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
	out := map[string]awsRuntimeConfigRows{}
	for _, stateRows := range stateByARN {
		for _, stateRow := range stateRows {
			if _, seen := out[stateRow.scopeID]; seen {
				continue
			}
			config, err := l.resolveConfigRowsForStateScope(ctx, stateRow.scopeID)
			if err != nil {
				return nil, err
			}
			out[stateRow.scopeID] = config
		}
	}
	if err := l.attachModuleBackedConfigRows(ctx, stateByARN, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) attachModuleBackedConfigRows(ctx context.Context, stateByARN map[string][]awsRuntimeStateResourceRow, configByStateScope map[string]awsRuntimeConfigRows) error {
	extResolver := &tfstate.ExternalModuleStateResolver{
		Loader:         tfstate.PostgresDriftEvidenceLoader{DB: l.DB, Logger: l.Logger, Instruments: l.Instruments},
		OverlaidConfig: l.OverlaidConfig,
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

func configRowFromExternalModuleResolution(anchor tfstatebackend.CommitAnchor, stateResourceType string, res tfstate.ExternalModuleStateResolution) *cloudruntime.ResourceRow {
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

func awsRuntimeManagementStatusForOwnerIssue(kind cloudruntime.FindingKind) string {
	status, _, _ := awsRuntimeOwnerIssueMetadata(kind)
	return status
}

func awsRuntimeMissingEvidenceForOwnerIssue(kind cloudruntime.FindingKind) string {
	_, missing, _ := awsRuntimeOwnerIssueMetadata(kind)
	return missing
}

func awsRuntimeWarningFlagForOwnerIssue(kind cloudruntime.FindingKind) string {
	_, _, warning := awsRuntimeOwnerIssueMetadata(kind)
	return warning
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

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) loadConfigRowsForAnchor(ctx context.Context, anchor tfstatebackend.CommitAnchor) (map[string]*cloudruntime.ResourceRow, error) {
	bundle, err := l.loadConfigBundleForAnchor(ctx, anchor)
	if err != nil {
		return nil, err
	}
	return bundle.byAddress, nil
}

func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) loadConfigBundleForAnchor(ctx context.Context, anchor tfstatebackend.CommitAnchor) (awsRuntimeConfigRows, error) {
	var (
		configByAddress map[string]*tfconfigstate.ResourceRow
		externalCalls   []tfstate.ExternalModuleCall
	)
	if l.OverlaidConfig != nil {
		overlaid, err := l.OverlaidConfig(ctx, anchor.ScopeID, anchor.CommitID)
		if err != nil {
			return awsRuntimeConfigRows{}, err
		}
		configByAddress = overlaid.ConfigByAddress()
		externalCalls, err = overlaid.ExternalModuleCalls(ctx, anchor.RepoID)
		if err != nil {
			return awsRuntimeConfigRows{}, err
		}
	} else {
		loader := tfstate.PostgresDriftEvidenceLoader{DB: l.DB, Logger: l.Logger, Instruments: l.Instruments}
		prefixMap, confidenceMap, calls, err := loader.LoadModulePrefixAndExternalCalls(ctx, anchor.ScopeID, anchor.CommitID, anchor.RepoID, loader.UnresolvedRecorder())
		if err != nil {
			return awsRuntimeConfigRows{}, err
		}
		configRows, err := loader.LoadConfigByAddress(ctx, anchor.ScopeID, anchor.CommitID, prefixMap, confidenceMap)
		if err != nil {
			return awsRuntimeConfigRows{}, err
		}
		configByAddress = configRows
		externalCalls = calls
	}
	out := make(map[string]*cloudruntime.ResourceRow, len(configByAddress))
	for address, row := range configByAddress {
		out[address] = &cloudruntime.ResourceRow{Address: row.Address, ResourceType: row.ResourceType, ScopeID: anchor.ScopeID, Attributes: configRowAttributesFromAnchor(anchor)}
	}
	return awsRuntimeConfigRows{byAddress: out, externalModules: tfstate.ExternalModuleCallsByAddress(externalCalls), anchor: anchor}, nil
}

func configRowAttributesFromAnchor(anchor tfstatebackend.CommitAnchor) map[string]string {
	repoID := strings.TrimSpace(anchor.RepoID)
	if repoID == "" {
		return nil
	}
	return map[string]string{"git_repo_id": repoID}
}

func parseStateSnapshotScope(scopeID string) (backendKind, locatorHash string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(scopeID), "state_snapshot:")
	if !ok {
		return "", "", false
	}
	backendKind, locatorHash, ok = strings.Cut(rest, ":")
	backendKind = strings.TrimSpace(backendKind)
	locatorHash = strings.TrimSpace(locatorHash)
	return backendKind, locatorHash, ok && backendKind != "" && locatorHash != ""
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
