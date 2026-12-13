// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"errors"
	"fmt"
	"testing"
)

// sqlStateStub mimics the SQLState accessor *pgconn.PgError exposes, so this
// dependency-neutral package needs no driver import.
type sqlStateStub string

func (e sqlStateStub) Error() string    { return "postgres error " + string(e) }
func (e sqlStateStub) SQLState() string { return string(e) }

type explicitRetry struct {
	retryable bool
	cause     error
}

func (e explicitRetry) Error() string   { return "explicit: " + e.cause.Error() }
func (e explicitRetry) Unwrap() error   { return e.cause }
func (e explicitRetry) Retryable() bool { return e.retryable }

func TestIsRetryableTransientSQLState(t *testing.T) {
	t.Parallel()

	for _, code := range []string{
		"57014", "55P03", "40P01", "40001", "57P01", "57P02", "57P03", "53300",
		"08000", "08001", "08003", "08004", "08006", "08007", "08P01",
	} {
		for name, err := range map[string]error{
			"direct":  sqlStateStub(code),
			"wrapped": fmt.Errorf("load facts: %w", sqlStateStub(code)),
			"joined":  errors.Join(errors.New("first"), sqlStateStub(code)),
		} {
			if !IsRetryable(err) {
				t.Errorf("IsRetryable(%s %s) = false, want true", name, code)
			}
		}
	}
}

func TestIsRetryableRejectsNonTransientSQLState(t *testing.T) {
	t.Parallel()

	for _, err := range []error{nil, errors.New("plain error")} {
		if code, ok := TransientSQLState(err); ok || code != "" {
			t.Errorf("TransientSQLState(%v) = (%q, %v), want (\"\", false)", err, code, ok)
		}
		if IsRetryable(err) {
			t.Errorf("IsRetryable(%v) = true, want false", err)
		}
	}

	for _, code := range []string{
		"", "42P01", "42703", "22P02", "23505", "23503", "40002", "53100",
		"53200", "54000", "57000", "57P04", "25P02",
		"08", "0800", "080061", "08p01", "08 bad\nstage=fake",
	} {
		if IsRetryable(fmt.Errorf("load facts: %w", sqlStateStub(code))) {
			t.Errorf("IsRetryable(%q) = true, want false", code)
		}
	}
}

func TestIsRetryableExplicitDecisionWinsOverSQLState(t *testing.T) {
	t.Parallel()

	if IsRetryable(explicitRetry{retryable: false, cause: sqlStateStub("57014")}) {
		t.Error("explicit Retryable()=false around 57014 = true, want false")
	}
	if !IsRetryable(explicitRetry{retryable: true, cause: sqlStateStub("42P01")}) {
		t.Error("explicit Retryable()=true around 42P01 = false, want true")
	}
}
