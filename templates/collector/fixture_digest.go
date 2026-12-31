// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

var producerFixtureDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ProducerFixtureDigest is the deterministic digest summary for one
// producer-emitted SDK result. Core and downstream consumers can verify a
// collector's emitted fixtures against Digest without copying static JSON
// fixtures into the core repository.
type ProducerFixtureDigest struct {
	Algorithm       string   `json:"algorithm"`
	Digest          string   `json:"digest"`
	ComponentID     string   `json:"component_id"`
	ProtocolVersion string   `json:"protocol_version"`
	State           string   `json:"state"`
	FactCount       int      `json:"fact_count"`
	FactKinds       []string `json:"fact_kinds"`
}

// CanonicalFixtureBytes returns deterministic UTF-8 JSON bytes for result
// without mutating caller-owned slices. Facts, redactions, and statuses are
// sorted canonically and encoding/json sorts object keys recursively.
func CanonicalFixtureBytes(result sdk.Result) ([]byte, error) {
	canonical := result
	if len(result.Facts) > 0 {
		facts := make([]sdk.Fact, len(result.Facts))
		for i, fact := range result.Facts {
			factCopy := fact
			if len(fact.Redactions) > 0 {
				redactions := make([]sdk.Redaction, len(fact.Redactions))
				copy(redactions, fact.Redactions)
				slices.SortFunc(redactions, func(a, b sdk.Redaction) int {
					return cmp.Or(
						cmp.Compare(a.Field, b.Field),
						cmp.Compare(a.Reason, b.Reason),
					)
				})
				factCopy.Redactions = redactions
			}
			facts[i] = factCopy
		}
		slices.SortFunc(facts, func(a, b sdk.Fact) int {
			return cmp.Or(
				cmp.Compare(a.Kind, b.Kind),
				cmp.Compare(a.StableKey, b.StableKey),
				cmp.Compare(a.SchemaVersion, b.SchemaVersion),
				cmp.Compare(a.SourceRef.RecordID, b.SourceRef.RecordID),
				cmp.Compare(a.SourceRef.URI, b.SourceRef.URI),
			)
		})
		canonical.Facts = facts
	}
	if len(result.Statuses) > 0 {
		statuses := make([]sdk.Status, len(result.Statuses))
		copy(statuses, result.Statuses)
		slices.SortFunc(statuses, func(a, b sdk.Status) int {
			return cmp.Or(
				cmp.Compare(string(a.Class), string(b.Class)),
				cmp.Compare(a.FailureClass, b.FailureClass),
				compareBool(a.Partial, b.Partial),
				cmp.Compare(a.WarningCount, b.WarningCount),
				cmp.Compare(a.FactCount, b.FactCount),
				cmp.Compare(a.RetryAfterSeconds, b.RetryAfterSeconds),
			)
		})
		canonical.Statuses = statuses
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return nil, fmt.Errorf("marshal canonical fixture: %w", err)
	}
	return raw, nil
}

func compareBool(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return 1
	}
	return -1
}

// ComputeProducerFixtureDigest hashes the canonical JSON encoding of result
// with SHA-256 and returns a summary suitable for digest-pinned verification.
func ComputeProducerFixtureDigest(result sdk.Result) (ProducerFixtureDigest, error) {
	raw, err := CanonicalFixtureBytes(result)
	if err != nil {
		return ProducerFixtureDigest{}, err
	}
	sum := sha256.Sum256(raw)
	kindSet := make(map[string]struct{}, len(result.Facts))
	for _, fact := range result.Facts {
		kindSet[fact.Kind] = struct{}{}
	}
	kinds := make([]string, 0, len(kindSet))
	for kind := range kindSet {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	return ProducerFixtureDigest{
		Algorithm:       "sha256",
		Digest:          "sha256:" + hex.EncodeToString(sum[:]),
		ComponentID:     result.Claim.ComponentID,
		ProtocolVersion: result.ProtocolVersion,
		State:           string(result.State),
		FactCount:       len(result.Facts),
		FactKinds:       kinds,
	}, nil
}

// VerifyProducerFixtureDigest fails closed unless expectedDigest is a valid
// lowercase sha256:<64-hex> digest that matches result's canonical bytes.
func VerifyProducerFixtureDigest(result sdk.Result, expectedDigest string) error {
	expected := strings.TrimSpace(expectedDigest)
	if !producerFixtureDigestPattern.MatchString(expected) {
		return fmt.Errorf("expected producer fixture digest %q must match sha256:<64-lowercase-hex>", expectedDigest)
	}
	actual, err := ComputeProducerFixtureDigest(result)
	if err != nil {
		return err
	}
	if actual.Digest != expected {
		return fmt.Errorf("producer fixture digest mismatch: got %s, want %s", actual.Digest, expected)
	}
	return nil
}
