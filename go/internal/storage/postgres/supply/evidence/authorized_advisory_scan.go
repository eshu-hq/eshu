// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// AuthorizedImpactAdvisoryFact is one scanned advisory row with its receipt binding.
type AuthorizedImpactAdvisoryFact struct {
	Envelope facts.Envelope
	// receiptCollectorInstanceID is the emitter the generation receipt pins
	// (receipt.collector_instance_id), not a payload self-claim: receipt
	// membership already binds fencing token, payload hash, and producer
	// grant, so this plain column is the authoritative instance binding.
	receiptCollectorInstanceID string
	payloadSHA                 string
}

// ScanAuthorizedImpactAdvisoryFact decodes the next advisory row from rows.
func ScanAuthorizedImpactAdvisoryFact(rows db.Rows) (AuthorizedImpactAdvisoryFact, error) {
	var row AuthorizedImpactAdvisoryFact
	var sourceSystem, sourceFactKey, sourceURI, sourceRecordID string
	var rawPayload []byte
	envelope := &row.Envelope
	if err := rows.Scan(
		&envelope.FactID, &envelope.ScopeID, &envelope.GenerationID,
		&envelope.FactKind, &envelope.StableFactKey, &envelope.SchemaVersion,
		&envelope.CollectorKind, &envelope.FencingToken, &envelope.SourceConfidence,
		&sourceSystem, &sourceFactKey, &sourceURI, &sourceRecordID,
		&envelope.ObservedAt, &envelope.IsTombstone, &rawPayload, &row.payloadSHA,
		&row.receiptCollectorInstanceID,
	); err != nil {
		return AuthorizedImpactAdvisoryFact{}, err
	}
	payload, err := payloadstore.UnmarshalFactPayload(rawPayload)
	if err != nil {
		return AuthorizedImpactAdvisoryFact{}, err
	}
	envelope.Payload = payload
	envelope.SourceRef = facts.Ref{
		SourceSystem: sourceSystem, ScopeID: envelope.ScopeID,
		GenerationID: envelope.GenerationID, FactKey: sourceFactKey,
		SourceURI: sourceURI, SourceRecordID: sourceRecordID,
	}
	return row, nil
}
