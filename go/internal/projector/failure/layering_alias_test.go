// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import (
	"reflect"
	"testing"

	contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"
)

// TestProjectorFailureAliasesLayer0 pins the Wave 1A inversion: every symbol
// this package re-exports must resolve to the identical Layer 0 definition
// in go/internal/contract/failure.
func TestProjectorFailureAliasesLayer0(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		got  any
		want any
	}{
		{"SourcePacedRelease", SourcePacedRelease{}, contractfailure.SourcePacedRelease{}},
		{"FailureClassification", FailureClassification{}, contractfailure.FailureClassification{}},
		{"StageError", StageError{}, contractfailure.StageError{}},
		{"InputValidationError", InputValidationError{}, contractfailure.InputValidationError{}},
		{"ResourceExhaustedError", ResourceExhaustedError{}, contractfailure.ResourceExhaustedError{}},
		{"TriageClass", TriageClass(""), contractfailure.TriageClass("")},
		{"FailureClass", FailureClass(""), contractfailure.FailureClass("")},
		{"RetryDisposition", RetryDisposition(""), contractfailure.RetryDisposition("")},
	} {
		if reflect.TypeOf(tc.got) != reflect.TypeOf(tc.want) {
			t.Fatalf("%s must alias contract/failure.%s", tc.name, tc.name)
		}
	}

	if ErrWorkSuperseded != contractfailure.ErrWorkSuperseded {
		t.Fatal("ErrWorkSuperseded must alias the Layer 0 sentinel")
	}
	if ErrWorkClaimConflict != contractfailure.ErrWorkClaimConflict {
		t.Fatal("ErrWorkClaimConflict must alias the Layer 0 sentinel")
	}
	if ErrWorkAckDeferred != contractfailure.ErrWorkAckDeferred {
		t.Fatal("ErrWorkAckDeferred must alias the Layer 0 sentinel")
	}
	if ReplayGenerationSupersededClass != contractfailure.ReplayGenerationSupersededClass {
		t.Fatal("ReplayGenerationSupersededClass must alias the Layer 0 value")
	}
	if reflect.ValueOf(TriageFailure).Pointer() != reflect.ValueOf(contractfailure.TriageFailure).Pointer() {
		t.Fatal("TriageFailure must alias the Layer 0 func")
	}
	if reflect.ValueOf(IsRetryable).Pointer() != reflect.ValueOf(contractfailure.IsRetryable).Pointer() {
		t.Fatal("IsRetryable must alias the Layer 0 func")
	}
	if reflect.ValueOf(ClassifyFailure).Pointer() != reflect.ValueOf(contractfailure.ClassifyFailure).Pointer() {
		t.Fatal("ClassifyFailure must alias the Layer 0 func")
	}
	if reflect.ValueOf(ResumeBoundHint).Pointer() != reflect.ValueOf(contractfailure.ResumeBoundHint).Pointer() {
		t.Fatal("ResumeBoundHint must alias the Layer 0 func")
	}
	if reflect.ValueOf(RetryAfterHint).Pointer() != reflect.ValueOf(contractfailure.RetryAfterHint).Pointer() {
		t.Fatal("RetryAfterHint must alias the Layer 0 func")
	}
}
