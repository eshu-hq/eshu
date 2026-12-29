// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

import (
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu-sdk/factschema"
)

// FactDecodeError wraps a classified *factschema.DecodeError so the durable-queue
// failure path treats a malformed payload as a terminal, operator-facing dead
// letter rather than a retry or a silent zero value.
//
// It self-classifies through the queue failure metadata interface (via
// errors.As): FailureClass returns the DecodeError's classification string
// ("input_invalid" for a missing/null required field) and Retryable returns
// false because replaying an unchanged malformed payload can never succeed.
type FactDecodeError struct {
	factKind string
	err      *factschema.DecodeError
}

// Error implements the error interface, naming the fact kind and the underlying
// classified decode failure.
func (e *FactDecodeError) Error() string {
	return fmt.Sprintf("decode %s payload: %s", e.factKind, e.err.Error())
}

// Unwrap exposes the underlying *factschema.DecodeError so errors.As can reach
// it (and its ErrUnsupportedSchemaMajor sentinel).
func (e *FactDecodeError) Unwrap() error {
	return e.err
}

// Retryable reports that a decode failure is terminal: replaying a fact with a
// missing or malformed required field can never succeed, so it must not re-enter
// the durable queue.
func (e *FactDecodeError) Retryable() bool {
	return false
}

// FailureClass returns the durable failure_class the dead-letter row carries.
func (e *FactDecodeError) FailureClass() string {
	return e.err.Classification
}

// NewFactDecodeError wraps a decode error returned by a factschema Decode*
// function into the self-classifying terminal failure.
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

// PartitionFailure classifies a fact decode error as either a quarantinable
// per-fact input_invalid failure or a fatal batch error. An unsupported schema
// major is version skew rather than a malformed payload and is returned fatally.
func PartitionFailure(factID, factKind string, err error) (QuarantinedFact, bool, error) {
	var decodeErr *FactDecodeError
	if errors.As(err, &decodeErr) &&
		decodeErr.err.Classification == factschema.ClassificationInputInvalid &&
		!errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
		return QuarantinedFact{
			FactID:         factID,
			FactKind:       factKind,
			Field:          decodeErr.err.Field,
			Classification: decodeErr.err.Classification,
		}, true, nil
	}
	return QuarantinedFact{}, false, err
}
