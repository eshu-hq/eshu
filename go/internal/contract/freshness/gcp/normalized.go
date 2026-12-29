// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Normalized returns the trigger with all fields trimmed and the observed
// instant in UTC.
func (t Trigger) Normalized() Trigger { return t.normalized() }

// stableTriggerID hashes the freshness key exactly as the former
// facts.StableID call did for a single string identity value, so stored
// trigger identities are unchanged by this move.
func stableTriggerID(factType, freshnessKey string) string {
	record := map[string]any{
		"fact_type": factType,
		"identity":  map[string]any{"freshness_key": freshnessKey},
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		panic(fmt.Sprintf("marshal stable id payload: %v", err))
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
