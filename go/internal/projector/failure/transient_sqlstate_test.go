// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type explicitRetry struct {
	retryable bool
	cause     error
}

func (e explicitRetry) Error() string   { return "explicit: " + e.cause.Error() }
func (e explicitRetry) Unwrap() error   { return e.cause }
func (e explicitRetry) Retryable() bool { return e.retryable }

func wrappedPgError(code string) error {
	return fmt.Errorf("load facts: %w", &pgconn.PgError{Code: code, Message: "boom"})
}

// TestClassifyTransientSQLState pins #12694: a transient Postgres SQLSTATE is a
// retryable timeout or dependency failure, never a projection bug.
func TestClassifyTransientSQLState(t *testing.T) {
	t.Parallel()

	cases := map[string]FailureClass{
		"57014": FailureClassTimeout,
		"55P03": FailureClassTimeout,
		"40P01": FailureClassDependencyUnavailable,
		"40001": FailureClassDependencyUnavailable,
		"57P01": FailureClassDependencyUnavailable,
		"57P02": FailureClassDependencyUnavailable,
		"57P03": FailureClassDependencyUnavailable,
		"53300": FailureClassDependencyUnavailable,
		"08006": FailureClassDependencyUnavailable,
		"08P01": FailureClassDependencyUnavailable,
	}
	wantCodes := map[string]string{"57014": "postgres_sqlstate_57014", "08P01": "postgres_sqlstate_08p01"}
	for code, wantClass := range cases {
		err := NewStageError("load_facts", wrappedPgError(code))
		if !IsRetryable(err) {
			t.Errorf("IsRetryable(%s) = false, want true", code)
		}
		got := ClassifyFailure(err, "project_work_item")
		if got.FailureClass != wantClass || got.RetryDisposition != RetryDispositionRetryable {
			t.Errorf("ClassifyFailure(%s) = %s/%s, want %s/retryable",
				code, got.FailureClass, got.RetryDisposition, wantClass)
		}
		if got.FailureStage != "load_facts" {
			t.Errorf("ClassifyFailure(%s) stage = %q, want load_facts", code, got.FailureStage)
		}
		if want, ok := wantCodes[code]; ok && got.FailureCode != want {
			t.Errorf("ClassifyFailure(%s) code = %q, want %q", code, got.FailureCode, want)
		}
	}
}

func TestClassifyNonTransientSQLStateStaysProjectionBug(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"42P01", "42703", "22P02", "23505", "23503"} {
		err := wrappedPgError(code)
		if IsRetryable(err) {
			t.Errorf("IsRetryable(%s) = true, want false", code)
		}
		got := ClassifyFailure(err, "project_work_item")
		if got.FailureClass != FailureClassProjectionBug || got.RetryDisposition != RetryDispositionManualReview {
			t.Errorf("ClassifyFailure(%s) = %s/%s, want projection_bug/manual_review",
				code, got.FailureClass, got.RetryDisposition)
		}
	}
}

func TestExplicitNonRetryableSQLStateTriagesAsTimeout(t *testing.T) {
	t.Parallel()

	err := explicitRetry{retryable: false, cause: wrappedPgError("57014")}
	if IsRetryable(err) {
		t.Fatal("IsRetryable() = true, want false: explicit decision wins")
	}
	record := TriageFailure(err, "project_work_item", IsRetryable(err), true)
	if record.FailureClass != string(TriageClassTimeout) {
		t.Fatalf("FailureClass = %q, want %q", record.FailureClass, TriageClassTimeout)
	}
}

func TestExplicitRetryableOverridesNonTransientSQLState(t *testing.T) {
	t.Parallel()

	if !IsRetryable(explicitRetry{retryable: true, cause: wrappedPgError("42P01")}) {
		t.Fatal("IsRetryable() = false, want true: explicit decision wins")
	}
}

// TestClassifySQLStateDoesNotOverrideSpecificClassification proves the
// SQLSTATE branch only refines errors that would otherwise be projection_bug.
func TestClassifySQLStateDoesNotOverrideSpecificClassification(t *testing.T) {
	t.Parallel()

	err := errors.Join(context.DeadlineExceeded, wrappedPgError("40P01"))
	if got := ClassifyFailure(err, "project_work_item"); got.FailureClass != FailureClassTimeout {
		t.Fatalf("class = %q, want %q", got.FailureClass, FailureClassTimeout)
	}
}
