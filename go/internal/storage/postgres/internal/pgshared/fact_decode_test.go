// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestNewFactDecodeErrorPreservesClassificationAndUnwraps(t *testing.T) {
	t.Parallel()

	underlying := &factschema.DecodeError{
		FactKind:       "aws_iam_principal",
		Classification: factschema.ClassificationInputInvalid,
		Err:            errors.New("missing arn"),
	}
	wrapped := NewFactDecodeError("aws_iam_principal", underlying)
	if wrapped.Retryable() {
		t.Fatal("Retryable() = true, want false")
	}
	if got := wrapped.FailureClass(); got != factschema.ClassificationInputInvalid {
		t.Fatalf("FailureClass() = %q, want %q", got, factschema.ClassificationInputInvalid)
	}
	if !errors.Is(wrapped, underlying) {
		t.Fatal("errors.Is(wrapped, underlying) = false, want true")
	}

	plainErr := errors.New("corrupt json")
	fallback := NewFactDecodeError("cloud_tag", plainErr)
	if got := fallback.FailureClass(); got != factschema.ClassificationInputInvalid {
		t.Fatalf("fallback FailureClass() = %q, want %q", got, factschema.ClassificationInputInvalid)
	}
	if !errors.Is(fallback, plainErr) {
		t.Fatal("errors.Is(fallback, plainErr) = false, want true")
	}
}

func TestFactschemaEnvelopeDefaultsVersionlessSchema(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"", PersistedVersionlessSchemaVersion} {
		got := FactschemaEnvelope(facts.Envelope{
			FactKind:      "aws_iam_principal",
			SchemaVersion: version,
			Payload:       map[string]any{"arn": "arn:aws:iam::123:role/test"},
		})
		if got.SchemaVersion != DefaultSchemaMajorVersion {
			t.Fatalf("version %q mapped to %q, want %q", version, got.SchemaVersion, DefaultSchemaMajorVersion)
		}
	}
	explicit := FactschemaEnvelope(facts.Envelope{FactKind: "aws_iam_principal", SchemaVersion: "2.0.0"})
	if explicit.SchemaVersion != "2.0.0" {
		t.Fatalf("explicit version = %q, want 2.0.0", explicit.SchemaVersion)
	}
}
