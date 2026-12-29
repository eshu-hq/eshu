// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	cloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// PostgresCloudIdentityPolicyEvidenceLoader reads Azure identity-policy source
// facts for one scope generation and maps each payload into the shared
// reducercloudinventory.CloudIdentityPolicyEvidenceRecord shape the admission path attaches
// by cloud_resource_uid. It returns only bounded enum/text fields plus keyed
// fingerprints; raw principal GUIDs and raw assignment scopes never leave the
// source payload.
type PostgresCloudIdentityPolicyEvidenceLoader struct {
	// DB executes the bounded source-fact read.
	DB db.Queryer
	// Logger, when set, records bounded skip diagnostics for undecodable rows.
	Logger *slog.Logger
}

const maxCloudIdentityPolicyEvidenceFieldLength = 256

// LoadCloudIdentityPolicyEvidence implements
// reducercloudinventory.CloudIdentityPolicyEvidenceLoader.
func (l PostgresCloudIdentityPolicyEvidenceLoader) LoadCloudIdentityPolicyEvidence(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]reducercloudinventory.CloudIdentityPolicyEvidenceRecord, error) {
	if l.DB == nil {
		return nil, fmt.Errorf("cloud identity policy evidence database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" {
		return nil, fmt.Errorf("cloud identity policy evidence scope ID must not be blank")
	}
	if generationID == "" {
		return nil, fmt.Errorf("cloud identity policy evidence generation ID must not be blank")
	}

	rows, err := l.DB.QueryContext(ctx, listCloudIdentityPolicyEvidenceForGenerationQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list cloud identity policy evidence source facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []reducercloudinventory.CloudIdentityPolicyEvidenceRecord
	for rows.Next() {
		var factKind, rawIdentity, stableFactKey string
		var payload []byte
		if err := rows.Scan(&factKind, &rawIdentity, &stableFactKey, &payload); err != nil {
			return nil, fmt.Errorf("scan cloud identity policy evidence source fact: %w", err)
		}
		record, ok := cloudIdentityPolicyEvidenceRecordFromRow(factKind, rawIdentity, stableFactKey, payload)
		if !ok {
			l.logSkippedIdentityPolicyRow(ctx, scopeID, generationID, factKind, rawIdentity)
			continue
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud identity policy evidence source facts: %w", err)
	}
	return records, nil
}

func cloudIdentityPolicyEvidenceRecordFromRow(
	factKind string,
	rawIdentity string,
	stableFactKey string,
	payload []byte,
) (reducercloudinventory.CloudIdentityPolicyEvidenceRecord, bool) {
	if factKind != cloud.AzureIdentityObservationFactKind {
		return reducercloudinventory.CloudIdentityPolicyEvidenceRecord{}, false
	}
	rawIdentity = strings.TrimSpace(rawIdentity)
	if cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAzure, rawIdentity).Outcome != cloudinventory.ResolutionOutcomeAdmitted {
		return reducercloudinventory.CloudIdentityPolicyEvidenceRecord{}, false
	}

	var decoded map[string]any
	if len(payload) > 0 {
		var err error
		decoded, err = payloadstore.UnmarshalFactPayload(payload)
		if err != nil {
			return reducercloudinventory.CloudIdentityPolicyEvidenceRecord{}, false
		}
	}
	record := reducercloudinventory.CloudIdentityPolicyEvidenceRecord{
		Provider:             cloudinventory.ProviderAzure,
		RawIdentity:          rawIdentity,
		EvidenceKey:          boundedIdentityPolicyString(stableFactKey),
		IdentityType:         boundedIdentityPolicyString(decoded["identity_type"]),
		RoleClass:            boundedIdentityPolicyString(decoded["role_class"]),
		PrincipalFingerprint: boundedIdentityPolicyString(decoded["principal_fingerprint"]),
		ClientFingerprint:    boundedIdentityPolicyString(decoded["client_fingerprint"]),
		ObjectFingerprint:    boundedIdentityPolicyString(decoded["object_fingerprint"]),
		TenantFingerprint:    boundedIdentityPolicyString(decoded["tenant_fingerprint"]),
	}
	if record.IdentityType == "" || !identityPolicyRecordHasFingerprint(record) {
		return reducercloudinventory.CloudIdentityPolicyEvidenceRecord{}, false
	}
	return record, true
}

func boundedIdentityPolicyString(value any) string {
	text := strings.TrimSpace(tfstate.CoerceJSONString(value))
	if len(text) <= maxCloudIdentityPolicyEvidenceFieldLength {
		return text
	}
	return text[:maxCloudIdentityPolicyEvidenceFieldLength]
}

func identityPolicyRecordHasFingerprint(record reducercloudinventory.CloudIdentityPolicyEvidenceRecord) bool {
	return record.PrincipalFingerprint != "" ||
		record.ClientFingerprint != "" ||
		record.ObjectFingerprint != "" ||
		record.TenantFingerprint != ""
}

func (l PostgresCloudIdentityPolicyEvidenceLoader) logSkippedIdentityPolicyRow(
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
		slog.String(telemetry.LogKeyFailureClass, "cloud_identity_policy_evidence_source_fact_decode"),
		slog.String("fact_kind", factKind),
	}
	attrs = append(attrs, telemetry.SafeResourceLogAttrs(rawIdentity)...)
	l.Logger.LogAttrs(ctx, slog.LevelWarn, "cloud identity policy evidence loader skipped source fact", attrs...)
}
