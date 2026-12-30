// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	cloudruntime "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// AWSRuntimeOwnerIssueMetadata maps a config-ownership finding kind to the
// management status, missing-evidence, and warning flags the drift rows
// carry when no single Terraform backend owner could be proven.
func AWSRuntimeOwnerIssueMetadata(kind cloudruntime.FindingKind) (status, missing, warning string) {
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

// LoadAWSDriftARNSnapshot reads one AWS scope generation's ARN snapshot:
// one payload identity per ARN, in ARN order, plus the input fingerprint
// over the snapshot (contract.ComputeARNInputFingerprint). It runs the same
// payload-hash expression the reopen listing fingerprints, so the stored
// value matches what the listing recomputes in SQL for identical input
// (#10878, first domain). The record path calls it for the generation the
// run just classified; the next run diffs the recorded snapshot against
// its fresh load to narrow to changed ARNs.
func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) LoadAWSDriftARNSnapshot(
	ctx context.Context,
	scopeID string,
	generationID string,
) (reducercontract.AWSDriftReopenSnapshot, error) {
	snapshot := reducercontract.AWSDriftReopenSnapshot{ScopeID: scopeID, GenerationID: generationID}
	if l.DB == nil {
		return snapshot, fmt.Errorf("aws cloud runtime drift evidence database is required")
	}
	rows, err := l.DB.QueryContext(ctx, backfill.AWSDriftSnapshotRowsSQL, scopeID, generationID)
	if err != nil {
		return snapshot, fmt.Errorf("list aws drift arn snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()
	hashes := map[string]string{}
	for rows.Next() {
		var arn, payloadHash string
		if err := rows.Scan(&arn, &payloadHash); err != nil {
			return snapshot, fmt.Errorf("scan aws drift arn snapshot: %w", err)
		}
		if strings.TrimSpace(arn) == "" {
			continue
		}
		hashes[arn] = payloadHash
	}
	if err := rows.Err(); err != nil {
		return snapshot, fmt.Errorf("iterate aws drift arn snapshot: %w", err)
	}
	arns := make([]string, 0, len(hashes))
	for arn := range hashes {
		arns = append(arns, arn)
	}
	sort.Strings(arns)
	aligned := make([]string, 0, len(arns))
	for _, arn := range arns {
		aligned = append(aligned, hashes[arn])
	}
	snapshot.ARNIDs = arns
	snapshot.ARNPayloadHashes = aligned
	snapshot.Fingerprint = reducercontract.ComputeARNInputFingerprint(hashes)
	return snapshot, nil
}

// LoadTerraformConfigByStateScope groups the Terraform-config rows for every
// distinct state scope named by matches, keyed by state scope ID and then by
// Terraform address. Scopes without a provable single owner are skipped:
// absent config is not proven unmanaged. It is the provider-neutral config
// entry the cloud inventory loader delegates to.
func (l PostgresAWSCloudRuntimeDriftEvidenceLoader) LoadTerraformConfigByStateScope(ctx context.Context, matches map[string]reducertfstatecloud.ActiveStateARNMatch) (map[string]map[string]*cloudruntime.ResourceRow, error) {
	if l.ConfigResolver == nil {
		return nil, nil
	}
	out := make(map[string]map[string]*cloudruntime.ResourceRow, len(matches))
	seenScopes := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		if _, seen := seenScopes[match.StateScopeID]; seen {
			continue
		}
		seenScopes[match.StateScopeID] = struct{}{}
		config, err := l.resolveConfigRowsForStateScope(ctx, match.StateScopeID)
		if err != nil {
			return nil, err
		}
		if config.OwnerIssue != "" {
			continue
		}
		out[match.StateScopeID] = config.ByAddress
	}
	return out, nil
}
