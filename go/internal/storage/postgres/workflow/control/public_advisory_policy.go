// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const reconcilePublicAdvisoriesQuery = `
SELECT eshu_security.reconcile_public_advisories_v1(
    $1,$2,$3::jsonb,$4,$5::uuid)`

type publicAdvisoryDesiredInstance struct {
	InstanceID    string          `json:"instance_id"`
	CollectorKind string          `json:"collector_kind"`
	Mode          string          `json:"mode"`
	Enabled       bool            `json:"enabled"`
	Bootstrap     bool            `json:"bootstrap"`
	ClaimsEnabled bool            `json:"claims_enabled"`
	DisplayName   string          `json:"display_name"`
	Configuration json.RawMessage `json:"configuration"`
	// Projection is the #11715 projection Go derives from the canonical
	// configuration text. Migration 368 stores it on the owned row, which the
	// 254 fence hides from the coordinator's own upsert and repair sweep, and
	// leaves it out of the policy fingerprint.
	Projection publicAdvisoryProjection `json:"projection"`
}

// publicAdvisoryProjection is the projection object of one payload element.
// ScanIntervalNS encodes as null when the interval is unset or unreadable.
type publicAdvisoryProjection struct {
	ExtensionHosted bool   `json:"extension_hosted"`
	ScanIntervalNS  *int64 `json:"scan_interval_ns"`
	Version         int    `json:"version"`
	SourceSHA256    string `json:"source_sha256"`
}

// newPublicAdvisoryProjection derives the payload projection from one
// document as PostgreSQL stores it, with the derivation the ordinary upsert
// and the repair sweep use.
func newPublicAdvisoryProjection(configuration pgshared.CanonicalCollectorConfiguration) publicAdvisoryProjection {
	derived := pgshared.DeriveCollectorInstanceProjection(configuration.Text, configuration.ScanInterval)
	projection := publicAdvisoryProjection{
		ExtensionHosted: derived.ExtensionHosted,
		Version:         pgshared.CollectorInstanceProjectionVersion,
		SourceSHA256:    hex.EncodeToString(pgshared.CollectorInstanceConfigurationSHA256(configuration.Text)),
	}
	if interval := derived.ScanIntervalNanoseconds(); interval.Valid {
		projection.ScanIntervalNS = &interval.Int64
	}
	return projection
}

// ReconcilePublicAdvisoryRegistrations atomically changes protected public
// advisory ownership and the corresponding collector configurations. The
// database compares a monotonic desired revision before changing any row.
// Each element carries its Go-derived collector_instances projection (#11715),
// read from PostgreSQL's canonical text before the transaction opens; the
// database stores it only on a row that is not current and whose stored
// configuration hashes to the same digest.
func (s *WorkflowControlStore) ReconcilePublicAdvisoryRegistrations(
	ctx context.Context, request workflow.PublicAdvisoryPolicyReconcile,
) error {
	if err := request.Validate(); err != nil {
		return err
	}
	if s.beginner == nil {
		return fmt.Errorf("public advisory reconciliation requires a transaction")
	}
	instances := append([]workflow.DesiredCollectorInstance(nil), request.Instances...)
	sort.Slice(instances, func(i, j int) bool { return instances[i].InstanceID < instances[j].InstanceID })
	documents := make([]string, 0, len(instances))
	for _, instance := range instances {
		documents = append(documents, instance.Configuration)
	}
	canonical, err := pgshared.CanonicalizeCollectorConfigurations(ctx, s.database, documents)
	if err != nil {
		return fmt.Errorf("reconcile public advisories: %w", err)
	}
	desired := make([]publicAdvisoryDesiredInstance, 0, len(instances))
	for i, instance := range instances {
		desired = append(desired, publicAdvisoryDesiredInstance{
			InstanceID: instance.InstanceID, CollectorKind: string(instance.CollectorKind),
			Mode: string(instance.Mode), Enabled: instance.Enabled,
			Bootstrap: instance.Bootstrap, ClaimsEnabled: instance.ClaimsEnabled,
			DisplayName:   instance.DisplayName,
			Configuration: json.RawMessage(instance.Configuration),
			Projection:    newPublicAdvisoryProjection(canonical[i]),
		})
	}
	encoded, err := json.Marshal(desired)
	if err != nil {
		return fmt.Errorf("encode public advisory policy: %w", err)
	}
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin public advisory reconciliation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, reconcilePublicAdvisoriesQuery,
		request.ExpectedRevision, request.DesiredRevision, string(encoded),
		request.ExpectedRoleRevision, request.ExpectedDatabaseIdentity)
	if err != nil {
		return fmt.Errorf("reconcile public advisories: %w", err)
	}
	if !rows.Next() {
		_ = rows.Close()
		return fmt.Errorf("reconcile public advisories: missing revision")
	}
	var installedRevision int64
	if err := rows.Scan(&installedRevision); err != nil {
		_ = rows.Close()
		return fmt.Errorf("scan public advisory revision: %w", err)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("read public advisory revision: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close public advisory revision: %w", err)
	}
	if installedRevision != request.DesiredRevision {
		return fmt.Errorf("public advisory revision mismatch")
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit public advisory reconciliation: %w", err)
	}
	return nil
}
