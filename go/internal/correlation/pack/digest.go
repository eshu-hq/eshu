// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// DigestPrefix names the digest algorithm in every pack digest.
const DigestPrefix = "sha256:"

// Digest returns the canonical SHA-256 digest of the pack. It hashes the
// compact JSON encoding of the normalized typed value, so the same pack hashes
// identically whether it was written as YAML or JSON, in any key order, with
// defaults spelled out or omitted. List order is part of the pack and changes
// the digest.
func (p Pack) Digest() (string, error) {
	canonical, err := json.Marshal(p.Normalized())
	if err != nil {
		return "", fmt.Errorf("marshal pack for digest: %w", err)
	}
	sum := sha256.Sum256(canonical)
	return DigestPrefix + hex.EncodeToString(sum[:]), nil
}
