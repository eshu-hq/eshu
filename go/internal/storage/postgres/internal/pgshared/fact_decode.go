// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	// DefaultSchemaMajorVersion is the schema version assumed when a persisted
	// fact carries no explicit version or the legacy "0.0.0" sentinel.
	DefaultSchemaMajorVersion = "1.0.0"

	// PersistedVersionlessSchemaVersion is the legacy schema_version sentinel
	// persisted on unversioned v1 fact rows.
	PersistedVersionlessSchemaVersion = "0.0.0"
)

// FactDecodeError wraps a classified factschema decode failure for storage
// loaders that feed reducer work. It keeps malformed payloads terminal and
// operator-visible instead of retrying or harvesting zero-value anchors.
type FactDecodeError struct {
	factKind string
	err      *factschema.DecodeError
}

func (e *FactDecodeError) Error() string {
	return fmt.Sprintf("decode %s payload: %s", e.factKind, e.err.Error())
}

func (e *FactDecodeError) Unwrap() error {
	return e.err
}

// Retryable reports false so classified decode errors never retry.
func (e *FactDecodeError) Retryable() bool {
	return false
}

// FailureClass returns the bounded factschema classification for the failure.
func (e *FactDecodeError) FailureClass() string {
	return e.err.Classification
}

// NewFactDecodeError preserves factschema classification metadata for
// storage-loader errors that flow into reducer queue failure handling.
func NewFactDecodeError(factKind string, err error) *FactDecodeError {
	var decodeErr *factschema.DecodeError
	if errors.As(err, &decodeErr) {
		return &FactDecodeError{factKind: factKind, err: decodeErr}
	}
	return &FactDecodeError{
		factKind: factKind,
		err: &factschema.DecodeError{
			FactKind:       factKind,
			Classification: factschema.ClassificationInputInvalid,
			Err:            err,
		},
	}
}

// FactschemaEnvelope adapts an internal fact envelope to the SDK decoder input
// while treating persisted "0.0.0" as a versionless v1 payload.
func FactschemaEnvelope(env facts.Envelope) factschema.Envelope {
	schemaVersion := env.SchemaVersion
	if schemaVersion == "" || schemaVersion == PersistedVersionlessSchemaVersion {
		schemaVersion = DefaultSchemaMajorVersion
	}
	return factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: schemaVersion,
		Payload:       env.Payload,
	}
}
