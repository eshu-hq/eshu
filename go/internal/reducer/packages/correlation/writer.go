// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	postgresdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The package-correlation fact kinds alias the factschema reducer-derived
// kinds. Exported because supply-chain, code-import, and replayeurs read the
// durable kinds without going through this writer.
const (
	PackageOwnershipFactKind   = factschema.FactKindReducerPackageOwnershipCorrelation
	PackageConsumptionFactKind = factschema.FactKindReducerPackageConsumptionCorrelation
	PackagePublicationFactKind = factschema.FactKindReducerPackagePublicationCorrelation
)

// PackageWrite carries package ownership, publication, and
// consumption decisions for durable reducer facts.
type PackageWrite struct {
	IntentID             string
	ScopeID              string
	GenerationID         string
	SourceSystem         string
	Cause                string
	OwnershipDecisions   []PackageSourceDecision
	ConsumptionDecisions []PackageConsumptionDecision
	PublicationDecisions []PackagePublicationDecision
}

// PackageWriteResult summarizes durable package correlation writes.
type PackageWriteResult struct {
	CanonicalWrites int
	FactsWritten    int
	EvidenceSummary string
}

// PackageWriter persists reducer-owned package correlations.
type PackageWriter interface {
	WriteCorrelations(context.Context, PackageWrite) (PackageWriteResult, error)
}

// PostgresPackageWriter stores ownership candidates and admitted
// consumption decisions in the shared fact store.
type PostgresPackageWriter struct {
	DB  factwrite.Execer
	Now func() time.Time
}

// WriteCorrelations persists source-hint ownership candidates,
// source-hint publication evidence, and manifest-backed consumption truth.
// Ownership and publication candidates keep canonical_writes=0 until stronger
// build, release, or CI evidence exists.
func (w PostgresPackageWriter) WriteCorrelations(
	ctx context.Context,
	write PackageWrite,
) (PackageWriteResult, error) {
	if w.DB == nil {
		return PackageWriteResult{}, fmt.Errorf("package correlation database is required")
	}
	now := factwrite.Now(w.Now)
	rows := make(
		[]factwrite.VersionedRow,
		0,
		len(write.OwnershipDecisions)+len(write.ConsumptionDecisions)+len(write.PublicationDecisions),
	)
	for _, decision := range write.OwnershipDecisions {
		row, err := w.buildRow(
			now,
			PackageOwnershipFactKind,
			packageOwnershipFactID(write, decision),
			packageOwnershipStableFactKey(write, decision),
			packageOwnershipPayload(write, decision),
		)
		if err != nil {
			return PackageWriteResult{}, err
		}
		rows = append(rows, row)
	}
	consumptionKeys := make([]packageConsumptionAlertKeyInput, 0, len(write.ConsumptionDecisions))
	for _, decision := range write.ConsumptionDecisions {
		payload := packageConsumptionPayload(write, decision)
		row, err := w.buildRow(
			now,
			PackageConsumptionFactKind,
			packageConsumptionFactID(write, decision),
			packageConsumptionStableFactKey(write, decision),
			payload,
		)
		if err != nil {
			return PackageWriteResult{}, err
		}
		rows = append(rows, row)
		consumptionKeys = append(consumptionKeys, packageConsumptionAlertKeyInput{
			FactID:       row.FactID,
			ScopeID:      row.ScopeID,
			GenerationID: row.GenerationID,
			RepositoryID: rawStringPayloadField(payload, "repository_id"),
			PackageID:    rawStringPayloadField(payload, "package_id"),
		})
	}
	for _, decision := range write.PublicationDecisions {
		row, err := w.buildRow(
			now,
			PackagePublicationFactKind,
			packagePublicationFactID(write, decision),
			packagePublicationStableFactKey(write, decision),
			packagePublicationPayload(write, decision),
		)
		if err != nil {
			return PackageWriteResult{}, err
		}
		rows = append(rows, row)
	}
	factsWritten := len(rows)
	// Bounded chunked bulk insert: ownership, consumption, and publication
	// rows share one fact_records table keyed by fact_id, so they upsert
	// safely through a single factwrite.BatchInsertVersionedFacts call in
	// O(N/batchSize) round-trips rather than one ExecContext per decision
	// across three separate loops. Whenever consumption facts are present,
	// refresh security_alert_reconciliation_keys atomically in the same
	// transaction (fact_records first, then sidecar delete+insert) so live
	// reducer_package_consumption_correlation rows never diverge from the
	// keyed security-alert reader (#12012).
	if len(consumptionKeys) == 0 {
		if err := factwrite.BatchInsertVersionedFacts(ctx, w.DB, rows); err != nil {
			return PackageWriteResult{}, err
		}
	} else if err := w.writeWithSecurityAlertKeys(ctx, rows, consumptionKeys); err != nil {
		return PackageWriteResult{}, err
	}
	canonicalWrites := countCanonicalWrites(write.ConsumptionDecisions)
	return PackageWriteResult{
		CanonicalWrites: canonicalWrites,
		FactsWritten:    factsWritten,
		EvidenceSummary: fmt.Sprintf(
			"wrote package correlations ownership=%d consumption=%d publication=%d canonical_writes=%d",
			len(write.OwnershipDecisions),
			len(write.ConsumptionDecisions),
			len(write.PublicationDecisions),
			canonicalWrites,
		),
	}, nil
}

// buildRow constructs the batched-insert row for one package correlation
// decision. It deliberately derives scope_id/generation_id/source_system/
// intent_id from the already-built payload map via payloadString — NOT from the
// PackageWrite struct fields — because the retired per-row
// writePayload helper derived them from that same payload map, and reading them
// the same way is what makes the batched insert provably byte-identical to the
// per-row canonicalVersionedReducerFactInsertQuery loop it replaces. Switching
// to the struct fields would only be equivalent if they always match the
// payload's values, which is not guaranteed at this seam; the indirection is the
// byte-identity contract, not accidental.
func (w PostgresPackageWriter) buildRow(
	now time.Time,
	factKind string,
	factID string,
	stableFactKey string,
	payload map[string]any,
) (factwrite.VersionedRow, error) {
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return factwrite.VersionedRow{}, fmt.Errorf("marshal package correlation payload: %w", err)
	}
	sourceSystem := payloadString(payload, "source_system")
	return factwrite.VersionedRow{
		FactID:           factID,
		ScopeID:          payloadString(payload, "scope_id"),
		GenerationID:     payloadString(payload, "generation_id"),
		FactKind:         factKind,
		StableFactKey:    stableFactKey,
		SchemaVersion:    facts.ReducerDerivedSchemaVersionV1,
		CollectorKind:    factwrite.CollectorKind(sourceSystem),
		SourceConfidence: facts.SourceConfidenceInferred,
		SourceSystem:     sourceSystem,
		SourceFactKey:    payloadString(payload, "intent_id"),
		ObservedAt:       now,
		IngestedAt:       now,
		Payload:          string(payloadJSON),
	}, nil
}

func packageOwnershipFactID(write PackageWrite, decision PackageSourceDecision) string {
	return PackageOwnershipFactKind + ":" + facts.StableID(
		PackageOwnershipFactKind,
		packageOwnershipIdentity(write, decision),
	)
}

func packageOwnershipStableFactKey(
	write PackageWrite,
	decision PackageSourceDecision,
) string {
	identity := packageOwnershipIdentity(write, decision)
	return strings.Join([]string{
		"package_ownership_correlation",
		strings.TrimSpace(fmt.Sprint(identity["scope_id"])),
		strings.TrimSpace(fmt.Sprint(identity["generation_id"])),
		strings.TrimSpace(fmt.Sprint(identity["package_id"])),
		strings.TrimSpace(fmt.Sprint(identity["source_url"])),
	}, ":")
}

func packageOwnershipIdentity(
	write PackageWrite,
	decision PackageSourceDecision,
) map[string]any {
	return map[string]any{
		"generation_id": strings.TrimSpace(write.GenerationID),
		"package_id":    strings.TrimSpace(decision.PackageID),
		"scope_id":      strings.TrimSpace(write.ScopeID),
		"source_url":    strings.TrimSpace(decision.SourceURL),
	}
}

func packageOwnershipPayload(
	write PackageWrite,
	decision PackageSourceDecision,
) map[string]any {
	return mustPackagePayload(typedPackageOwnershipPayload(write, decision))
}

func packageConsumptionFactID(write PackageWrite, decision PackageConsumptionDecision) string {
	return PackageConsumptionFactKind + ":" + facts.StableID(
		PackageConsumptionFactKind,
		packageConsumptionIdentity(write, decision),
	)
}

func packageConsumptionStableFactKey(
	write PackageWrite,
	decision PackageConsumptionDecision,
) string {
	identity := packageConsumptionIdentity(write, decision)
	return strings.Join([]string{
		"package_consumption_correlation",
		strings.TrimSpace(fmt.Sprint(identity["scope_id"])),
		strings.TrimSpace(fmt.Sprint(identity["generation_id"])),
		strings.TrimSpace(fmt.Sprint(identity["package_id"])),
		strings.TrimSpace(fmt.Sprint(identity["repository_id"])),
		strings.TrimSpace(fmt.Sprint(identity["relative_path"])),
	}, ":")
}

func packageConsumptionIdentity(
	write PackageWrite,
	decision PackageConsumptionDecision,
) map[string]any {
	return map[string]any{
		"generation_id":  strings.TrimSpace(write.GenerationID),
		"package_id":     strings.TrimSpace(decision.PackageID),
		"relative_path":  strings.TrimSpace(decision.RelativePath),
		"repository_id":  strings.TrimSpace(decision.RepositoryID),
		"scope_id":       strings.TrimSpace(write.ScopeID),
		"package_name":   strings.TrimSpace(decision.PackageName),
		"manifest_range": strings.TrimSpace(decision.DependencyRange),
	}
}

func packageConsumptionPayload(
	write PackageWrite,
	decision PackageConsumptionDecision,
) map[string]any {
	return mustPackagePayload(typedPackageConsumptionPayload(write, decision))
}

func packagePublicationFactID(write PackageWrite, decision PackagePublicationDecision) string {
	return PackagePublicationFactKind + ":" + facts.StableID(
		PackagePublicationFactKind,
		packagePublicationIdentity(write, decision),
	)
}

func packagePublicationStableFactKey(
	write PackageWrite,
	decision PackagePublicationDecision,
) string {
	identity := packagePublicationIdentity(write, decision)
	return strings.Join([]string{
		"package_publication_correlation",
		strings.TrimSpace(fmt.Sprint(identity["scope_id"])),
		strings.TrimSpace(fmt.Sprint(identity["generation_id"])),
		strings.TrimSpace(fmt.Sprint(identity["package_id"])),
		strings.TrimSpace(fmt.Sprint(identity["version_id"])),
		strings.TrimSpace(fmt.Sprint(identity["source_url"])),
		strings.TrimSpace(fmt.Sprint(identity["source_hint_kind"])),
		strings.TrimSpace(fmt.Sprint(identity["source_hint_version_id"])),
		strings.TrimSpace(fmt.Sprint(identity["source_hint_fact_id"])),
	}, ":")
}

func packagePublicationIdentity(
	write PackageWrite,
	decision PackagePublicationDecision,
) map[string]any {
	return map[string]any{
		"generation_id":          strings.TrimSpace(write.GenerationID),
		"package_id":             strings.TrimSpace(decision.PackageID),
		"scope_id":               strings.TrimSpace(write.ScopeID),
		"source_url":             strings.TrimSpace(decision.SourceURL),
		"version_id":             strings.TrimSpace(decision.VersionID),
		"source_hint_fact_id":    strings.TrimSpace(decision.SourceHintFactID),
		"source_hint_kind":       strings.TrimSpace(decision.SourceHintKind),
		"source_hint_version_id": strings.TrimSpace(decision.SourceHintVersionID),
	}
}

func packagePublicationPayload(
	write PackageWrite,
	decision PackagePublicationDecision,
) map[string]any {
	return mustPackagePayload(typedPackagePublicationPayload(write, decision))
}

func mustPackagePayload(payload map[string]any, err error) map[string]any {
	if err != nil {
		panic(fmt.Sprintf("encode package correlation payload: %v", err))
	}
	return payload
}

// payloadString forwards to [payloadcore.PayloadString].
func payloadString(payload map[string]any, key string) string {
	return payloadcore.PayloadString(payload, key)
}

type sqlTxBeginner interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

type packageConsumptionAlertKeyInput struct {
	FactID, ScopeID, GenerationID, RepositoryID, PackageID string
}

type packageConsumptionAlertKeyRow struct {
	FactID, ScopeID, GenerationID, KeyKind, KeyValue string
}

const deletePackageConsumptionSecurityAlertKeysQuery = `
DELETE FROM security_alert_reconciliation_keys
WHERE fact_id = ANY($1::text[])
`

const insertPackageConsumptionSecurityAlertKeysQuery = `
INSERT INTO security_alert_reconciliation_keys (
    fact_id, scope_id, generation_id, key_kind, key_value
)
SELECT fact_id, scope_id, generation_id, key_kind, key_value
FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[])
    AS v(fact_id, scope_id, generation_id, key_kind, key_value)
ON CONFLICT (fact_id, key_kind, key_value) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id
`

// rawStringPayloadField returns a payload field's string value verbatim without
// trimming or case folding, matching storage/postgres.securityAlertReconciliationKeyRows.
func rawStringPayloadField(payload map[string]any, key string) string {
	if value, ok := payload[key].(string); ok {
		return value
	}
	return ""
}

func (w PostgresPackageWriter) writeWithSecurityAlertKeys(
	ctx context.Context,
	rows []factwrite.VersionedRow,
	consumptionKeys []packageConsumptionAlertKeyInput,
) error {
	run := func(exec factwrite.Execer) error {
		if err := factwrite.BatchInsertVersionedFacts(ctx, exec, rows); err != nil {
			return err
		}
		return refreshPackageConsumptionSecurityAlertKeys(ctx, exec, consumptionKeys)
	}
	var (
		exec     factwrite.Execer
		commit   func() error
		rollback func() error
	)
	switch beginner := w.DB.(type) {
	case sqlTxBeginner:
		tx, err := beginner.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin package correlation write transaction: %w", err)
		}
		exec, commit, rollback = tx, tx.Commit, tx.Rollback
	case postgresdb.Beginner:
		tx, err := beginner.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin package correlation write transaction: %w", err)
		}
		exec, commit, rollback = tx, tx.Commit, tx.Rollback
	default:
		return run(w.DB)
	}
	defer func() { _ = rollback() }()
	if err := run(exec); err != nil {
		return err
	}
	if err := commit(); err != nil {
		return fmt.Errorf("commit package correlation write transaction: %w", err)
	}
	return nil
}

func refreshPackageConsumptionSecurityAlertKeys(
	ctx context.Context,
	exec factwrite.Execer,
	inputs []packageConsumptionAlertKeyInput,
) error {
	deduped := factwrite.DedupeRowsByFactID(inputs, func(in packageConsumptionAlertKeyInput) string { return in.FactID })
	if len(deduped) == 0 {
		return nil
	}
	factIDs := make([]string, len(deduped))
	keyRows := make([]packageConsumptionAlertKeyRow, 0, len(deduped)*2)
	for i, in := range deduped {
		factIDs[i] = in.FactID
		if in.RepositoryID != "" {
			keyRows = append(keyRows, packageConsumptionAlertKeyRow{in.FactID, in.ScopeID, in.GenerationID, "repository", in.RepositoryID})
		}
		if in.PackageID != "" {
			keyRows = append(keyRows, packageConsumptionAlertKeyRow{in.FactID, in.ScopeID, in.GenerationID, "package", in.PackageID})
		}
	}
	for start := 0; start < len(factIDs); start += factwrite.BatchSize {
		end := min(start+factwrite.BatchSize, len(factIDs))
		if _, err := exec.ExecContext(ctx, deletePackageConsumptionSecurityAlertKeysQuery, array.StringArray(factIDs[start:end])); err != nil {
			return fmt.Errorf("delete package consumption security alert reconciliation keys: %w", err)
		}
	}
	for start := 0; start < len(keyRows); start += factwrite.BatchSize {
		chunk := keyRows[start:min(start+factwrite.BatchSize, len(keyRows))]
		n := len(chunk)
		cFactIDs, cScopeIDs, cGenIDs, cKinds, cValues := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
		for i, row := range chunk {
			cFactIDs[i], cScopeIDs[i], cGenIDs[i], cKinds[i], cValues[i] = row.FactID, row.ScopeID, row.GenerationID, row.KeyKind, row.KeyValue
		}
		if _, err := exec.ExecContext(ctx, insertPackageConsumptionSecurityAlertKeysQuery,
			array.StringArray(cFactIDs), array.StringArray(cScopeIDs), array.StringArray(cGenIDs), array.StringArray(cKinds), array.StringArray(cValues),
		); err != nil {
			return fmt.Errorf("insert package consumption security alert reconciliation keys (%d rows): %w", n, err)
		}
	}
	return nil
}
