// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// cloudResourceUID computes the CloudResource node uid Eshu core assigns to a
// scanned cloud resource: the hex SHA-256 of the JSON object
// {"fact_type":"CloudResource","identity":{account_id, region, resource_id,
// resource_type}}. encoding/json sorts map keys, so the bytes are stable. The
// plugin must reproduce the core uid exactly or its edges would name nodes
// that do not exist; the core pilot proof checks this against core.
func cloudResourceUID(accountID, region, resourceType, resourceID string) string {
	record := map[string]any{
		"fact_type": "CloudResource",
		"identity": map[string]any{
			"account_id":    accountID,
			"region":        region,
			"resource_id":   resourceID,
			"resource_type": resourceType,
		},
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		// A map of strings always marshals; this cannot happen.
		panic("rolechain: marshal CloudResource identity: " + err.Error())
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
