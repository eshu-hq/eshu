// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factdecode

import (
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu-sdk/factschema"
	factdecodecontract "github.com/eshu-hq/eshu/go/internal/contract/fact/decode"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// FactDecodeError wraps a classified *factschema.DecodeError so the reducer's
// durable-queue failure path treats a malformed payload as a terminal,
// operator-facing dead letter rather than a retry or a silent zero value.
type FactDecodeError = factdecodecontract.FactDecodeError

// NewFactDecodeError wraps a decode error returned by a factschema Decode*
// function into the reducer's self-classifying terminal failure.
func NewFactDecodeError(factKind string, err error) *FactDecodeError {
	return factdecodecontract.NewFactDecodeError(factKind, err)
}

// PartitionDecodeFailures is the single classifier every batch extractor routes
// a decode error through.
func PartitionDecodeFailures(env facts.Envelope, err error) (QuarantinedFact, bool, error) {
	return factdecodecontract.PartitionFailure(env.FactID, env.FactKind, err)
}

// attributeShapeError is the family-agnostic contract behind an
// attribute-shape failure (issue #6358). Any family's typed-attribute Decode*
// error earns field extraction by reporting its failing attribute path; the
// adapters below match it with errors.As, so this package never names a
// single family's concrete error type and carries no per-family import.
type attributeShapeError interface {
	error
	AttributeShapeField() string
}

// attributeShapeField extracts the failing attribute path from err: the
// contract's AttributeShapeField when err (or anything it wraps) implements
// it, or err.Error() as a fallback so the field text is preserved even if a
// future caller passes a non-contract error value.
func attributeShapeField(err error) string {
	field := err.Error()
	var shapeErr attributeShapeError
	if errors.As(err, &shapeErr) {
		field = shapeErr.AttributeShapeField()
	}
	return field
}

// QuarantinedAttributeShapeFact builds a QuarantinedFact for a service-specific
// attribute field that failed one of a family's bounded typed-attribute Decode*
// functions (issue #4631) — for example
// awsv1.DecodeResourceEC2VolumeAttributes rejecting a present-but-non-bool
// "encrypted" value. Any error behind the attributeShapeError contract is
// accepted, not only the AWS shape. This is distinct from
// PartitionDecodeFailures, which
// classifies a whole-envelope *FactDecodeError: an attribute-shape failure
// happens AFTER the envelope's identity fields already decoded successfully,
// so the envelope itself is not malformed, only one service-specific field
// inside it. Routing it through the same QuarantinedFact dead-letter surface
// keeps the failure visible (counted + logged) instead of silently
// substituting a zero/empty derived value, matching the accuracy contract a
// missing required field already gets.
func QuarantinedAttributeShapeFact(env facts.Envelope, err error) QuarantinedFact {
	return QuarantinedFact{
		FactID:         env.FactID,
		FactKind:       env.FactKind,
		Field:          attributeShapeField(err),
		Classification: factschema.ClassificationInputInvalid,
	}
}

// AttributeShapeAsFactDecodeError adapts a service-specific attribute decode
// error (any error behind the attributeShapeError contract, e.g. an
// *awsv1.AttributeShapeError from one of the bounded typed-attribute Decode*
// functions, issue #4631) into a *FactDecodeError so a caller that
// already routes its envelope decode errors through PartitionDecodeFailures
// (for example cloudResourceNodeRow) can propagate an attribute-shape failure
// through that same, unmodified quarantine path. The resulting
// *FactDecodeError classifies as input_invalid and names the specific
// attribute field (not just the envelope) in its Field, so the quarantine's
// operator-facing "missing_field" log carries the precise failing path.
func AttributeShapeAsFactDecodeError(factKind string, err error) error {
	field := attributeShapeField(err)
	return NewFactDecodeError(factKind, &factschema.DecodeError{
		FactKind:       factKind,
		Classification: factschema.ClassificationInputInvalid,
		Field:          field,
		Err:            err,
	})
}

// ErrBlankIdentity marks a fact whose required identity field decoded as
// present but blank or whitespace-only. Typed-schema presence validation
// accepts such a value (the key exists and is not null), but the trimmed
// identity is empty, so the fact can never produce a stable row key:
// downstream current-state stores reject a blank key for the WHOLE batch,
// which would abort the intent for every valid fact in the generation.
// Projectors detect the blank identity after building a row and route it
// through BlankIdentityError so PartitionDecodeFailures quarantines only
// that one fact as input_invalid.
var ErrBlankIdentity = errors.New("blank required identity field")

// BlankIdentityError builds the self-classifying terminal decode failure
// for a fact of factKind whose required identity payload field is blank or
// whitespace-only. The result satisfies PartitionDecodeFailures (it
// classifies input_invalid and names field), and errors.Is reaches
// ErrBlankIdentity through the wrapped cause.
func BlankIdentityError(factKind string, field string) error {
	return NewFactDecodeError(factKind, &factschema.DecodeError{
		FactKind:       factKind,
		Classification: factschema.ClassificationInputInvalid,
		Field:          field,
		Err:            fmt.Errorf("%w: %s", ErrBlankIdentity, field),
	})
}

// DedupeQuarantined merges quarantined-fact lists from extractors that
// decoded the same generation more than once (for example a correlation
// handler plus a read-model projector over the same envelopes), keeping
// the first entry per non-blank fact id so RecordQuarantinedFacts counts
// and logs each malformed fact exactly once. Entries with a blank fact id
// cannot be proven duplicates of each other, so they are always kept.
// It returns nil when every input list is empty.
func DedupeQuarantined(lists ...[]QuarantinedFact) []QuarantinedFact {
	var out []QuarantinedFact
	seen := map[string]struct{}{}
	for _, list := range lists {
		for _, q := range list {
			if q.FactID != "" {
				if _, dup := seen[q.FactID]; dup {
					continue
				}
				seen[q.FactID] = struct{}{}
			}
			out = append(out, q)
		}
	}
	return out
}

// InputInvalidSubSignals returns the Result.SubSignals map carrying the count of
// facts quarantined as input_invalid during this intent, or nil when none were.
// Returning nil for the zero case keeps the service log line from emitting a
// noise "input_invalid_facts=0" signal on the overwhelming majority of intents
// that decode cleanly; a non-zero count is the operator's per-intent flag that
// this intent skipped malformed facts (each one also on the counter + error log).
func InputInvalidSubSignals(count int) map[string]float64 {
	if count == 0 {
		return nil
	}
	return map[string]float64{"input_invalid_facts": float64(count)}
}
