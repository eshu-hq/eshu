// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import (
	"errors"
	"testing"
)

// TestMovedTransientSQLState pins the SQLSTATE classifier moved from
// go/internal/reducer/contract.
func TestMovedTransientSQLState(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"57014", "55P03", "40P01", "40001", "53300", "08006"} {
		if got, ok := TransientSQLState(stateErrorStub(code)); !ok || got != code {
			t.Fatalf("TransientSQLState(%q) = (%q, %v), want (%q, true)", code, got, ok, code)
		}
	}
	if _, ok := TransientSQLState(stateErrorStub("42P01")); ok {
		t.Fatal("TransientSQLState(42P01) must not be transient")
	}
	if _, ok := TransientSQLState(nil); ok {
		t.Fatal("TransientSQLState(nil) must not be transient")
	}
	if _, ok := TransientSQLState(errors.New("plain")); ok {
		t.Fatal("TransientSQLState(plain) must not be transient")
	}
	if !IsRetryable(explicitRetryStub{retryable: true}) {
		t.Fatal("IsRetryable must honor an explicit retryable marker")
	}
	if IsRetryable(explicitRetryStub{retryable: false}) {
		t.Fatal("IsRetryable must honor an explicit non-retryable marker")
	}
	if !IsRetryable(stateErrorStub("57014")) {
		t.Fatal("IsRetryable must treat a transient SQLSTATE as retryable")
	}
	if IsRetryable(errors.New("plain")) {
		t.Fatal("IsRetryable must reject a plain error")
	}
}

type stateErrorStub string

func (e stateErrorStub) Error() string    { return "postgres error " + string(e) }
func (e stateErrorStub) SQLState() string { return string(e) }

type explicitRetryStub struct {
	retryable bool
	cause     error
}

func (e explicitRetryStub) Error() string { return "explicit" }
func (e explicitRetryStub) Retryable() bool {
	return e.retryable
}
func (e explicitRetryStub) Unwrap() error { return e.cause }
