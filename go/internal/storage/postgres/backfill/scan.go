// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// ScanFactEnvelope scans one fact_records row into an Envelope. The column
// order must match the fact loaders' SELECT lists: fact_id, scope_id,
// generation_id, fact_kind, stable_fact_key, schema_version, collector_kind,
// fencing_token, source_confidence, source_system, source_fact_key,
// source_uri, source_record_id, observed_at, is_tombstone, payload. It lives
// in the engine package because the deferred-backfill fact loaders are its
// primary consumers; the root fact families share it through this seam so the
// row shape has one home (issue #7794).
func ScanFactEnvelope(rows db.Rows) (facts.Envelope, error) {
	envelope, _, err := ScanFactEnvelopeWithPayloadSize(rows)
	return envelope, err
}

// ScanFactEnvelopeWithPayloadSize scans one fact_records row like
// ScanFactEnvelope and also returns the length in bytes of the raw payload
// column as the driver delivered it, before JSON decoding. Loaders use it to
// report scanned bytes (for example eshu_dp_repository_catalog_load_payload_bytes,
// issue #9567) without re-encoding the decoded payload.
func ScanFactEnvelopeWithPayloadSize(rows db.Rows) (facts.Envelope, int, error) {
	var factID string
	var scopeID string
	var generationID string
	var factKind string
	var stableFactKey string
	var schemaVersion string
	var collectorKind string
	var fencingToken int64
	var sourceConfidence string
	var sourceSystem string
	var sourceFactKey string
	var sourceURI string
	var sourceRecordID string
	var observedAt time.Time
	var isTombstone bool
	var rawPayload []byte

	if err := rows.Scan(
		&factID,
		&scopeID,
		&generationID,
		&factKind,
		&stableFactKey,
		&schemaVersion,
		&collectorKind,
		&fencingToken,
		&sourceConfidence,
		&sourceSystem,
		&sourceFactKey,
		&sourceURI,
		&sourceRecordID,
		&observedAt,
		&isTombstone,
		&rawPayload,
	); err != nil {
		return facts.Envelope{}, 0, err
	}

	payload, err := payloadstore.UnmarshalFactPayload(rawPayload)
	if err != nil {
		return facts.Envelope{}, 0, err
	}

	return facts.Envelope{
		FactID:           factID,
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         factKind,
		StableFactKey:    stableFactKey,
		SchemaVersion:    schemaVersion,
		CollectorKind:    collectorKind,
		FencingToken:     fencingToken,
		SourceConfidence: sourceConfidence,
		ObservedAt:       observedAt.UTC(),
		Payload:          payload,
		IsTombstone:      isTombstone,
		SourceRef: facts.Ref{
			SourceSystem:   sourceSystem,
			ScopeID:        scopeID,
			GenerationID:   generationID,
			FactKey:        sourceFactKey,
			SourceURI:      sourceURI,
			SourceRecordID: sourceRecordID,
		},
	}, len(rawPayload), nil
}

// ScanTypedFileEnvelope scans one fact_records row like ScanFactEnvelope but
// decodes the payload through the typed file-payload decode
// (typed file-payload decode), carrying only the keys the reachability
// readers consume. It errors only on a scan failure or malformed JSON, never
// on a shape mismatch.
func ScanTypedFileEnvelope(rows db.Rows) (facts.Envelope, error) {
	envelope, _, err := ScanTypedFileEnvelopeWithPayloadSize(rows)
	return envelope, err
}

// ScanTypedFileEnvelopeWithPayloadSize scans one fact_records row like
// ScanFactEnvelopeWithPayloadSize but decodes the payload through the typed
// file-payload decode (typed file-payload decode) and also returns the
// raw payload byte length, so byte accounting stays on raw bytes read.
func ScanTypedFileEnvelopeWithPayloadSize(rows db.Rows) (facts.Envelope, int, error) {
	var factID string
	var scopeID string
	var generationID string
	var factKind string
	var stableFactKey string
	var schemaVersion string
	var collectorKind string
	var fencingToken int64
	var sourceConfidence string
	var sourceSystem string
	var sourceFactKey string
	var sourceURI string
	var sourceRecordID string
	var observedAt time.Time
	var isTombstone bool
	var rawPayload []byte

	if err := rows.Scan(
		&factID,
		&scopeID,
		&generationID,
		&factKind,
		&stableFactKey,
		&schemaVersion,
		&collectorKind,
		&fencingToken,
		&sourceConfidence,
		&sourceSystem,
		&sourceFactKey,
		&sourceURI,
		&sourceRecordID,
		&observedAt,
		&isTombstone,
		&rawPayload,
	); err != nil {
		return facts.Envelope{}, 0, err
	}

	typedPayload, err := payloadstore.DecodeTypedFilePayload(rawPayload)
	if err != nil {
		return facts.Envelope{}, 0, err
	}
	envelope := facts.Envelope{
		FactID: factID, ScopeID: scopeID,
		Payload: contractsupply.ProjectTypedFilePayloadMap(typedPayload), IsTombstone: isTombstone,
	}
	envelope.FactKind = factKind
	envelope.GenerationID = generationID
	envelope.StableFactKey = stableFactKey
	envelope.SchemaVersion = schemaVersion
	envelope.CollectorKind = collectorKind
	envelope.FencingToken = fencingToken
	envelope.SourceConfidence = sourceConfidence
	envelope.ObservedAt = observedAt.UTC()
	envelope.SourceRef = facts.Ref{
		SourceSystem:   sourceSystem,
		ScopeID:        scopeID,
		GenerationID:   generationID,
		FactKey:        sourceFactKey,
		SourceURI:      sourceURI,
		SourceRecordID: sourceRecordID,
	}
	return envelope, len(rawPayload), nil
}
