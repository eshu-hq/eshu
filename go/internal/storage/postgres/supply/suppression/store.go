// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppression

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	factstreaming "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/streaming"
)

const vulnerabilitySuppressionScopeID = "operator:vulnerability_suppressions"

const ensureVulnerabilitySuppressionScopeQuery = `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES (
    $1, 'vulnerability_intelligence', 'eshu_policy', $1, NULL,
    'vulnerability_intelligence', $1, $2, $2, 'pending', NULL, '{}'::jsonb
)
ON CONFLICT (scope_id) DO NOTHING
`

const lockVulnerabilitySuppressionScopeQuery = `
SELECT scope_id
FROM ingestion_scopes
WHERE scope_id = $1
FOR UPDATE
`

const latestVulnerabilitySuppressionGenerationQuery = `
SELECT generation_id, status, ingested_at
FROM scope_generations
WHERE scope_id = '` + vulnerabilitySuppressionScopeID + `'
  AND status IN ('pending', 'active', 'failed')
ORDER BY ingested_at DESC, generation_id DESC
LIMIT 1
`

const listVulnerabilitySuppressionPayloadsQuery = `
SELECT stable_fact_key, payload
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = 'vulnerability.suppression'
  AND is_tombstone = FALSE
ORDER BY stable_fact_key
`

// VulnerabilitySuppressionMutation is one validated operator suppression
// payload ready for an atomic immutable-generation upsert.
type VulnerabilitySuppressionMutation struct {
	SuppressionID string
	Payload       map[string]any
	ObservedAt    time.Time
}

// VulnerabilitySuppressionMutationResult reports the durable generation that
// contains the requested suppression and whether a new generation was created.
type VulnerabilitySuppressionMutationResult struct {
	SuppressionID string
	GenerationID  string
	Changed       bool
}

type vulnerabilitySuppressionGeneration struct {
	generationID string
	status       string
	ingestedAt   time.Time
}

// VulnerabilitySuppressionStore persists the complete operator suppression set
// as immutable scope generations.
type VulnerabilitySuppressionStore struct {
	beginner db.Beginner
	now      func() time.Time
}

// NewVulnerabilitySuppressionStore creates a suppression store over a
// transactional database handle.
func NewVulnerabilitySuppressionStore(database db.ExecQueryer) *VulnerabilitySuppressionStore {
	store := &VulnerabilitySuppressionStore{now: time.Now}
	if beginner, ok := database.(db.Beginner); ok {
		store.beginner = beginner
	}
	return store
}

// Upsert atomically merges one suppression into the latest operator generation
// and enqueues its projector work. A failed latest generation remains the
// lineage parent so an identical retry creates one recoverable successor.
func (s *VulnerabilitySuppressionStore) Upsert(
	ctx context.Context,
	mutation VulnerabilitySuppressionMutation,
) (VulnerabilitySuppressionMutationResult, error) {
	if s == nil || s.beginner == nil {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("vulnerability suppression store requires transactions")
	}
	mutation.SuppressionID = strings.TrimSpace(mutation.SuppressionID)
	if mutation.SuppressionID == "" {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("suppression_id is required")
	}
	if mutation.ObservedAt.IsZero() {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("observed_at is required")
	}
	if len(mutation.Payload) == 0 {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("suppression payload is required")
	}
	decoded, err := factschema.DecodeVulnerabilitySuppression(factschema.Envelope{
		FactKind:      factschema.FactKindVulnerabilitySuppression,
		SchemaVersion: chain.VulnerabilitySuppressionSchemaVersionV1,
		Payload:       mutation.Payload,
	})
	if err != nil {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("decode vulnerability suppression payload: %w", err)
	}
	if strings.TrimSpace(decoded.SuppressionID) != mutation.SuppressionID {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("payload suppression_id must match mutation suppression_id")
	}

	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("begin vulnerability suppression transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	observedAt := mutation.ObservedAt.UTC()
	if _, err := tx.ExecContext(
		ctx,
		ensureVulnerabilitySuppressionScopeQuery,
		vulnerabilitySuppressionScopeID,
		observedAt,
	); err != nil {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("ensure vulnerability suppression scope: %w", err)
	}
	if err := lockVulnerabilitySuppressionScope(ctx, tx); err != nil {
		return VulnerabilitySuppressionMutationResult{}, err
	}
	priorGeneration, err := latestVulnerabilitySuppressionGeneration(ctx, tx)
	if err != nil {
		return VulnerabilitySuppressionMutationResult{}, err
	}
	ingestedAt := s.now().UTC()
	if !priorGeneration.ingestedAt.IsZero() &&
		!ingestedAt.After(priorGeneration.ingestedAt) {
		ingestedAt = priorGeneration.ingestedAt.Add(time.Microsecond)
	}
	priorGenerationID := priorGeneration.generationID
	priorGenerationFailed := priorGeneration.status == "failed"
	payloads, err := loadVulnerabilitySuppressionPayloads(ctx, tx, priorGenerationID)
	if err != nil {
		return VulnerabilitySuppressionMutationResult{}, err
	}
	incomingJSON, err := json.Marshal(mutation.Payload)
	if err != nil {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("marshal vulnerability suppression payload: %w", err)
	}
	if existing, ok := payloads[mutation.SuppressionID]; ok &&
		bytes.Equal(existing, incomingJSON) &&
		!priorGenerationFailed {
		if err := tx.Commit(); err != nil {
			return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("commit vulnerability suppression no-op: %w", err)
		}
		return VulnerabilitySuppressionMutationResult{
			SuppressionID: mutation.SuppressionID,
			GenerationID:  priorGenerationID,
			Changed:       false,
		}, nil
	}
	payloads[mutation.SuppressionID] = incomingJSON

	fingerprint := vulnerabilitySuppressionSetFingerprint(payloads)
	generationID := vulnerabilitySuppressionGenerationID(priorGenerationID, fingerprint)
	if err := insertVulnerabilitySuppressionGeneration(
		ctx, tx, generationID, fingerprint, observedAt, ingestedAt,
	); err != nil {
		return VulnerabilitySuppressionMutationResult{}, err
	}
	if err := writeVulnerabilitySuppressionFacts(
		ctx, tx, generationID, payloads, ingestedAt,
	); err != nil {
		return VulnerabilitySuppressionMutationResult{}, err
	}
	queue := projectorqueue.NewProjectorQueue(tx, "", 0)
	queue.Now = func() time.Time { return ingestedAt }
	if err := queue.Enqueue(ctx, vulnerabilitySuppressionScopeID, generationID); err != nil {
		return VulnerabilitySuppressionMutationResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE ingestion_scopes
SET observed_at=$2,
    ingested_at=$3,
    status=CASE WHEN active_generation_id IS NULL THEN 'pending' ELSE status END
WHERE scope_id=$1`, vulnerabilitySuppressionScopeID, observedAt, ingestedAt); err != nil {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("update vulnerability suppression scope: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return VulnerabilitySuppressionMutationResult{}, fmt.Errorf("commit vulnerability suppression transaction: %w", err)
	}
	return VulnerabilitySuppressionMutationResult{
		SuppressionID: mutation.SuppressionID,
		GenerationID:  generationID,
		Changed:       true,
	}, nil
}

func lockVulnerabilitySuppressionScope(ctx context.Context, tx db.Transaction) error {
	rows, err := tx.QueryContext(ctx, lockVulnerabilitySuppressionScopeQuery, vulnerabilitySuppressionScopeID)
	if err != nil {
		return fmt.Errorf("lock vulnerability suppression scope: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return fmt.Errorf("lock vulnerability suppression scope: %w", err)
		}
		return fmt.Errorf("vulnerability suppression scope was not created")
	}
	var scopeID string
	if err := rows.Scan(&scopeID); err != nil {
		return fmt.Errorf("scan vulnerability suppression scope lock: %w", err)
	}
	return nil
}

func latestVulnerabilitySuppressionGeneration(
	ctx context.Context,
	tx db.Transaction,
) (vulnerabilitySuppressionGeneration, error) {
	rows, err := tx.QueryContext(
		ctx,
		latestVulnerabilitySuppressionGenerationQuery,
	)
	if err != nil {
		return vulnerabilitySuppressionGeneration{}, fmt.Errorf(
			"load latest vulnerability suppression generation: %w",
			err,
		)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return vulnerabilitySuppressionGeneration{}, fmt.Errorf(
				"load latest vulnerability suppression generation: %w",
				err,
			)
		}
		return vulnerabilitySuppressionGeneration{}, nil
	}
	var generation vulnerabilitySuppressionGeneration
	if err := rows.Scan(
		&generation.generationID,
		&generation.status,
		&generation.ingestedAt,
	); err != nil {
		return vulnerabilitySuppressionGeneration{}, fmt.Errorf(
			"scan latest vulnerability suppression generation: %w",
			err,
		)
	}
	return generation, nil
}

func loadVulnerabilitySuppressionPayloads(
	ctx context.Context,
	tx db.Transaction,
	generationID string,
) (map[string]json.RawMessage, error) {
	payloads := make(map[string]json.RawMessage)
	if generationID == "" {
		return payloads, nil
	}
	rows, err := tx.QueryContext(
		ctx,
		listVulnerabilitySuppressionPayloadsQuery,
		vulnerabilitySuppressionScopeID,
		generationID,
	)
	if err != nil {
		return nil, fmt.Errorf("load vulnerability suppression payloads: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			stableFactKey string
			payload       []byte
		)
		if err := rows.Scan(&stableFactKey, &payload); err != nil {
			return nil, fmt.Errorf("scan vulnerability suppression payload: %w", err)
		}
		canonical, err := canonicalizeVulnerabilitySuppressionPayload(payload)
		if err != nil {
			return nil, fmt.Errorf("canonicalize vulnerability suppression %q: %w", stableFactKey, err)
		}
		payloads[stableFactKey] = canonical
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate vulnerability suppression payloads: %w", err)
	}
	return payloads, nil
}

func canonicalizeVulnerabilitySuppressionPayload(payload []byte) (json.RawMessage, error) {
	value, err := payloadstore.UnmarshalFactPayload(payload)
	if err != nil {
		return nil, err
	}
	if value == nil {
		value = map[string]any{}
	}
	return json.Marshal(value)
}

func vulnerabilitySuppressionSetFingerprint(payloads map[string]json.RawMessage) string {
	keys := make([]string, 0, len(payloads))
	for key := range payloads {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	digest := sha256.New()
	for _, key := range keys {
		_, _ = digest.Write([]byte(key))
		_, _ = digest.Write([]byte{0})
		_, _ = digest.Write(payloads[key])
		_, _ = digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func vulnerabilitySuppressionGenerationID(priorGenerationID string, fingerprint string) string {
	sum := sha256.Sum256([]byte(priorGenerationID + "\x00" + fingerprint))
	return "suppression_" + hex.EncodeToString(sum[:16])
}

func vulnerabilitySuppressionFactID(generationID string, stableFactKey string) string {
	sum := sha256.Sum256([]byte(generationID + "\x00" + stableFactKey))
	return "suppression_fact_" + hex.EncodeToString(sum[:16])
}

func insertVulnerabilitySuppressionGeneration(
	ctx context.Context,
	tx db.Transaction,
	generationID string,
	fingerprint string,
	observedAt time.Time,
	ingestedAt time.Time,
) error {
	_, err := tx.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, source_commit_sha,
    is_delta, observed_at, ingested_at, status, activated_at, superseded_at, payload
) VALUES (
    $1, $2, 'snapshot', $3, NULL, false, $4, $5, 'pending', NULL, NULL, '{}'::jsonb
)`,
		generationID,
		vulnerabilitySuppressionScopeID,
		"sha256:"+fingerprint,
		observedAt,
		ingestedAt,
	)
	if err != nil {
		return fmt.Errorf("insert vulnerability suppression generation: %w", err)
	}
	return nil
}

func writeVulnerabilitySuppressionFacts(
	ctx context.Context,
	tx db.Transaction,
	generationID string,
	payloads map[string]json.RawMessage,
	observedAt time.Time,
) error {
	keys := make([]string, 0, len(payloads))
	for key := range payloads {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	factStream := make(chan facts.Envelope, len(keys))
	for _, key := range keys {
		payload, err := payloadstore.UnmarshalFactPayload(payloads[key])
		if err != nil {
			return fmt.Errorf("decode vulnerability suppression %q for persistence: %w", key, err)
		}
		factID := vulnerabilitySuppressionFactID(generationID, key)
		factStream <- facts.Envelope{
			FactID:           factID,
			ScopeID:          vulnerabilitySuppressionScopeID,
			GenerationID:     generationID,
			FactKind:         chain.VulnerabilitySuppressionFactKind,
			StableFactKey:    key,
			SchemaVersion:    chain.VulnerabilitySuppressionSchemaVersionV1,
			CollectorKind:    "vulnerability_intelligence",
			SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt:       observedAt,
			Payload:          payload,
			SourceRef: facts.Ref{
				SourceSystem: "eshu_policy",
				ScopeID:      vulnerabilitySuppressionScopeID,
				GenerationID: generationID,
				FactKey:      key,
			},
		}
	}
	close(factStream)
	if _, err := factstreaming.UpsertStreamingFacts(
		ctx,
		tx,
		factStream,
		vulnerabilitySuppressionScopeID,
		generationID,
		nil,
	); err != nil {
		return fmt.Errorf("persist vulnerability suppression facts: %w", err)
	}
	return nil
}
