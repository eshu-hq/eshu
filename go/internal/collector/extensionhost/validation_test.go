// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestSourceRejectsUnclaimedWorkItemAsTerminalInvalidClaim(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	item.Status = workflow.WorkItemStatusPending
	source := mustNewSource(t, &recordingRunner{result: completeResult(item)}, nil)

	_, ok, err := source.NextClaimed(context.Background(), item)
	if err == nil {
		t.Fatal("NextClaimed() error = nil, want invalid claim error")
	}
	if ok {
		t.Fatal("NextClaimed() ok = true, want false")
	}
	assertFailure(t, err, FailureClassInvalidClaim, true)
}

func TestSourceRejectsUnboundedStatusFailureClass(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	result := baseResult(item, sdkcollector.ResultRetryable)
	result.Statuses = []sdkcollector.Status{{
		Class:             sdkcollector.StatusFailure,
		FailureClass:      " rate_limited ",
		RetryAfterSeconds: 30,
	}}
	source := mustNewSource(t, &recordingRunner{result: result}, nil)

	_, ok, err := source.NextClaimed(context.Background(), item)
	if err == nil {
		t.Fatal("NextClaimed() error = nil, want bounded status validation error")
	}
	if ok {
		t.Fatal("NextClaimed() ok = true, want false")
	}
	assertFailure(t, err, FailureClassInvalidResult, true)
}

// TestValidateBoundedStatusesRefinedClass pins how the host bounds a
// collector-refined "<class>.<reason>" failure class (eshu-hq/eshu#9289): the
// dotted token is one class under the existing pattern, and malformed tokens
// still fail the result as invalid.
func TestValidateBoundedStatusesRefinedClass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		class   string
		wantErr bool
	}{
		{name: "base class", class: "invalid_config"},
		{name: "refined class", class: "invalid_config.target_scope_mismatch"},
		{name: "refined class at the bound", class: "a." + strings.Repeat("b", 94)},
		{name: "leading dot", class: ".target_scope_mismatch", wantErr: true},
		{name: "first past the bound", class: "a." + strings.Repeat("b", 95), wantErr: true},
		{name: "far over the bound", class: "invalid_config." + strings.Repeat("a", 90), wantErr: true},
		{name: "uppercase reason", class: "invalid_config.Target", wantErr: true},
		{name: "space in reason", class: "invalid_config.bad reason", wantErr: true},
		{name: "padded", class: " invalid_config.target_scope_mismatch", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := sdkcollector.Result{Statuses: []sdkcollector.Status{{
				Class:        sdkcollector.StatusFailure,
				FailureClass: tc.class,
			}}}
			err := ValidateBoundedStatuses(result)
			if tc.wantErr && err == nil {
				t.Fatalf("ValidateBoundedStatuses(%q) error = nil, want rejection", tc.class)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateBoundedStatuses(%q) error = %v, want accepted", tc.class, err)
			}
		})
	}
}

// TestValidateBoundedStatusesErrorOmitsRawValue pins eshu-hq/eshu#9310: a
// status with an over-long failure_class containing characters outside the
// pattern is rejected with an error that never carries the raw
// extension-supplied value, so untrusted text cannot reach operator logs or
// the stored failure message through invalid_result. The hostile input leads
// with out-of-alphabet bytes, so the exact-match assertion fails on a
// truncation-only mutant and pins the alphabet filter, not just the length.
func TestValidateBoundedStatusesErrorOmitsRawValue(t *testing.T) {
	t.Parallel()

	hostile := "!$(x)" + strings.Repeat("b", 100)
	result := sdkcollector.Result{Statuses: []sdkcollector.Status{{
		Class:        sdkcollector.StatusFailure,
		FailureClass: hostile,
	}}}
	err := ValidateBoundedStatuses(result)
	if err == nil {
		t.Fatal("ValidateBoundedStatuses(hostile) error = nil, want rejection")
	}
	// The filter drops '!', '$', '(', ')' and keeps 'x' plus the next 15
	// alphabet bytes; a truncation-only mutant would emit "!$(x)bbbbbbbbbbb".
	want := `status.failure_class is not bounded (105 bytes, prefix "x` + strings.Repeat("b", 15) + `")`
	if err.Error() != want {
		t.Fatalf("ValidateBoundedStatuses error = %q, want %q", err.Error(), want)
	}
}
