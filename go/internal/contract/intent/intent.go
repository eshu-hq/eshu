// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Row is one durable shared-domain projection intent.
type Row struct {
	IntentID         string
	ProjectionDomain string
	PartitionKey     string
	ScopeID          string
	AcceptanceUnitID string
	RepositoryID     string
	SourceRunID      string
	GenerationID     string
	Payload          map[string]any
	CreatedAt        time.Time
	CompletedAt      *time.Time
}

// Input holds the parameters for building one deterministic shared projection
// intent row.
type Input struct {
	ProjectionDomain string
	PartitionKey     string
	IdentityKey      string
	ScopeID          string
	AcceptanceUnitID string
	RepositoryID     string
	SourceRunID      string
	GenerationID     string
	Payload          map[string]any
	CreatedAt        time.Time
}

// Build builds one deterministic shared projection intent row.
func Build(input Input) Row {
	acceptanceUnitID := strings.TrimSpace(input.AcceptanceUnitID)
	if acceptanceUnitID == "" {
		acceptanceUnitID = strings.TrimSpace(input.RepositoryID)
	}
	identityPartitionKey := input.PartitionKey
	if strings.TrimSpace(input.IdentityKey) != "" {
		identityPartitionKey = strings.TrimSpace(input.IdentityKey)
	}
	intentID := StableIntentID(map[string]string{
		"acceptance_unit_id": acceptanceUnitID,
		"generation_id":      input.GenerationID,
		"partition_key":      identityPartitionKey,
		"projection_domain":  input.ProjectionDomain,
		"repository_id":      input.RepositoryID,
		"scope_id":           strings.TrimSpace(input.ScopeID),
		"source_run_id":      input.SourceRunID,
	})
	return Row{
		IntentID:         intentID,
		ProjectionDomain: input.ProjectionDomain,
		PartitionKey:     input.PartitionKey,
		ScopeID:          strings.TrimSpace(input.ScopeID),
		AcceptanceUnitID: acceptanceUnitID,
		RepositoryID:     input.RepositoryID,
		SourceRunID:      input.SourceRunID,
		GenerationID:     input.GenerationID,
		Payload:          input.Payload,
		CreatedAt:        input.CreatedAt,
		CompletedAt:      nil,
	}
}

// StableIntentID computes a deterministic intent identifier.
func StableIntentID(identity map[string]string) string {
	wrapper := map[string]any{
		"identity": identity,
	}
	payload, err := json.Marshal(wrapper)
	if err != nil {
		panic(fmt.Sprintf("marshal identity: %v", err))
	}
	digest := sha256.Sum256(payload)
	return fmt.Sprintf("%x", digest)
}

// AcceptanceKey identifies one authoritative freshness slice.
type AcceptanceKey struct {
	ScopeID          string
	AcceptanceUnitID string
	SourceRunID      string
}

// AcceptanceKey returns the bounded-unit freshness key for the row.
func (row Row) AcceptanceKey() (AcceptanceKey, bool) {
	scopeID := strings.TrimSpace(row.ScopeID)
	if scopeID == "" && row.Payload != nil {
		scopeID = strings.TrimSpace(anyToString(row.Payload["scope_id"]))
	}
	acceptanceUnitID := strings.TrimSpace(row.AcceptanceUnitID)
	if acceptanceUnitID == "" && row.Payload != nil {
		acceptanceUnitID = strings.TrimSpace(anyToString(row.Payload["acceptance_unit_id"]))
	}
	if acceptanceUnitID == "" {
		acceptanceUnitID = strings.TrimSpace(row.RepositoryID)
	}
	sourceRunID := strings.TrimSpace(row.SourceRunID)
	if scopeID == "" || acceptanceUnitID == "" || sourceRunID == "" {
		return AcceptanceKey{}, false
	}
	return AcceptanceKey{
		ScopeID:          scopeID,
		AcceptanceUnitID: acceptanceUnitID,
		SourceRunID:      sourceRunID,
	}, true
}

func anyToString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func payloadStr(payload map[string]any, key string) string {
	val, ok := payload[key]
	if !ok {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(val))
	if s == "<nil>" {
		return ""
	}
	return s
}
