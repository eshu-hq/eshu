// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collectorcursor

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Cursor field and metadata size bounds enforced at the Go validation boundary
// before hitting PostgreSQL CHECK constraints.
const (
	MaxCursorValueBytes   = 4096
	MaxETagBytes          = 512
	MaxSerialBytes        = 256
	MaxGenerationIDBytes  = 512
	MaxMetadataEntries    = 16
	MaxMetadataKeyBytes   = 64
	MaxMetadataValueBytes = 256
	MaxMetadataJSONBytes  = 4096
)

// Outcome classifies the collector run outcome recorded alongside a scope cursor.
type Outcome string

const (
	// OutcomeComplete marks a cursor advanced by a complete generation commit.
	OutcomeComplete Outcome = "complete"
	// OutcomePartial marks a cursor advanced by a partial generation commit.
	OutcomePartial Outcome = "partial"
	// OutcomeUnchanged marks a cursor verified or rotated by an unchanged claim.
	OutcomeUnchanged Outcome = "unchanged"
)

// Valid reports whether o is one of the closed cursor outcome values allowed by
// collector_scope_cursors.last_outcome.
func (o Outcome) Valid() bool {
	switch o {
	case OutcomeComplete, OutcomePartial, OutcomeUnchanged:
		return true
	default:
		return false
	}
}

// Key uniquely identifies one durable cursor row in collector_scope_cursors.
type Key struct {
	CollectorInstanceID string
	CollectorKind       string
	ScopeID             string
}

// Cursor is the stored snapshot of one scope cursor row.
type Cursor struct {
	Key              Key
	CursorValue      string
	ETag             string
	Serial           string
	WatermarkAt      *time.Time
	Metadata         map[string]string
	CASVersion       int64
	LastGenerationID string
	LastOutcome      Outcome
	UpdatedAt        time.Time
	LastUnchangedAt  *time.Time
}

// Update carries a bounded candidate cursor update for CompareAndAdvance.
type Update struct {
	CursorValue  string
	ETag         string
	Serial       string
	WatermarkAt  *time.Time
	Metadata     map[string]string
	GenerationID string
	Outcome      Outcome
	ObservedAt   time.Time
}

// ErrCASConflict reports that a cursor write observed a stale cas_version or
// raced with a concurrent initial insert for the same Key.
var ErrCASConflict = errors.New("collector scope cursor cas conflict")

// CASConflictError is the typed error returned when CompareAndAdvance or
// TouchUnchanged affects zero rows due to a concurrent cursor change.
//
// It wraps ErrCASConflict and explicitly marks itself non-terminal so
// ClaimedService retries the claim under standard commit_failure classification.
type CASConflictError struct {
	Key             Key
	ExpectedVersion int64
	Operation       string
}

// Error formats a bounded diagnostic message without exposing cursor tokens.
func (e *CASConflictError) Error() string {
	op := strings.TrimSpace(e.Operation)
	if op == "" {
		op = "write"
	}
	return fmt.Sprintf(
		"collector scope cursor %s conflict (kind=%q, expected_version=%d): %v",
		op,
		e.Key.CollectorKind,
		e.ExpectedVersion,
		ErrCASConflict,
	)
}

// Unwrap exposes ErrCASConflict for errors.Is checks.
func (e *CASConflictError) Unwrap() error {
	return ErrCASConflict
}

// TerminalFailure reports false so ClaimedService retries CAS conflicts instead
// of terminating the work item.
func (e *CASConflictError) TerminalFailure() bool {
	return false
}

// ValidateKey checks that all primary-key segments are non-blank and free of
// NUL bytes.
func ValidateKey(key Key) error {
	_, err := normalizeKey(key)
	return err
}

func normalizeKey(key Key) (Key, error) {
	instanceID := strings.TrimSpace(key.CollectorInstanceID)
	if instanceID == "" {
		return Key{}, errors.New("collector scope cursor requires collector_instance_id")
	}
	if strings.ContainsRune(instanceID, 0) {
		return Key{}, errors.New("collector scope cursor collector_instance_id must not contain NUL bytes")
	}
	kind := strings.TrimSpace(key.CollectorKind)
	if kind == "" {
		return Key{}, errors.New("collector scope cursor requires collector_kind")
	}
	if strings.ContainsRune(kind, 0) {
		return Key{}, errors.New("collector scope cursor collector_kind must not contain NUL bytes")
	}
	scopeID := strings.TrimSpace(key.ScopeID)
	if scopeID == "" {
		return Key{}, errors.New("collector scope cursor requires scope_id")
	}
	if strings.ContainsRune(scopeID, 0) {
		return Key{}, errors.New("collector scope cursor scope_id must not contain NUL bytes")
	}
	return Key{
		CollectorInstanceID: instanceID,
		CollectorKind:       kind,
		ScopeID:             scopeID,
	}, nil
}

// ValidateUpdate validates all byte, control-character, outcome, and metadata
// bounds on a candidate cursor update.
func ValidateUpdate(update Update) error {
	_, err := validateAndEncodeUpdate(update)
	return err
}

func validateAndEncodeUpdate(update Update) (string, error) {
	if len(update.CursorValue) > MaxCursorValueBytes {
		return "", fmt.Errorf("collector scope cursor cursor_value exceeds %d bytes", MaxCursorValueBytes)
	}
	if strings.ContainsRune(update.CursorValue, 0) {
		return "", errors.New("collector scope cursor cursor_value must not contain NUL bytes")
	}
	if len(update.ETag) > MaxETagBytes {
		return "", fmt.Errorf("collector scope cursor etag exceeds %d bytes", MaxETagBytes)
	}
	if hasDisallowedHeaderChars(update.ETag) {
		return "", errors.New("collector scope cursor etag must not contain NUL, CR, or LF bytes")
	}
	if len(update.Serial) > MaxSerialBytes {
		return "", fmt.Errorf("collector scope cursor serial exceeds %d bytes", MaxSerialBytes)
	}
	if hasDisallowedHeaderChars(update.Serial) {
		return "", errors.New("collector scope cursor serial must not contain NUL, CR, or LF bytes")
	}
	if err := validateGenerationID(update.GenerationID); err != nil {
		return "", err
	}
	if !update.Outcome.Valid() {
		return "", fmt.Errorf("collector scope cursor outcome %q is invalid", update.Outcome)
	}
	return encodeMetadataJSON(update.Metadata)
}

func validateGenerationID(generationID string) error {
	if len(generationID) > MaxGenerationIDBytes {
		return fmt.Errorf("collector scope cursor generation_id exceeds %d bytes", MaxGenerationIDBytes)
	}
	if strings.ContainsRune(generationID, 0) {
		return errors.New("collector scope cursor generation_id must not contain NUL bytes")
	}
	return nil
}

func encodeMetadataJSON(metadata map[string]string) (string, error) {
	if len(metadata) == 0 {
		return "{}", nil
	}
	if len(metadata) > MaxMetadataEntries {
		return "", fmt.Errorf("collector scope cursor metadata exceeds %d entries", MaxMetadataEntries)
	}
	for k, v := range metadata {
		if len(k) == 0 || len(k) > MaxMetadataKeyBytes {
			return "", fmt.Errorf("collector scope cursor metadata key length must be in 1..%d bytes", MaxMetadataKeyBytes)
		}
		if strings.ContainsRune(k, 0) {
			return "", errors.New("collector scope cursor metadata key must not contain NUL bytes")
		}
		if len(v) > MaxMetadataValueBytes {
			return "", fmt.Errorf("collector scope cursor metadata value exceeds %d bytes", MaxMetadataValueBytes)
		}
		if strings.ContainsRune(v, 0) {
			return "", errors.New("collector scope cursor metadata value must not contain NUL bytes")
		}
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return "", fmt.Errorf("encode collector scope cursor metadata: %w", err)
	}
	if len(encoded) > MaxMetadataJSONBytes {
		return "", fmt.Errorf("collector scope cursor metadata JSON exceeds %d bytes", MaxMetadataJSONBytes)
	}
	return string(encoded), nil
}

func hasDisallowedHeaderChars(value string) bool {
	return strings.ContainsAny(value, "\x00\r\n")
}
