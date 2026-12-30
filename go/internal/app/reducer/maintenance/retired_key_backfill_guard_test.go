// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

func TestWarnRetiredKeyBackfillConvergence(t *testing.T) {
	t.Parallel()

	t.Run("nil logger is a no-op", func(t *testing.T) {
		t.Parallel()
		called := false
		warnRetiredKeyBackfillConvergence(context.Background(), func(context.Context, statusstore.SQLQueryer) (factkeys.RetiredKeyBackfillConvergence, error) {
			called = true
			return factkeys.RetiredKeyBackfillConvergence{}, nil
		}, statusstore.SQLQueryer{}, nil)
		if called {
			t.Fatal("check should not run when logger is nil")
		}
	})

	t.Run("converged stays silent", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		warnRetiredKeyBackfillConvergence(context.Background(), func(context.Context, statusstore.SQLQueryer) (factkeys.RetiredKeyBackfillConvergence, error) {
			return factkeys.RetiredKeyBackfillConvergence{}, nil
		}, statusstore.SQLQueryer{}, logger)
		if buf.Len() != 0 {
			t.Fatalf("unexpected log: %s", buf.String())
		}
	})

	t.Run("warns loudly when alert or relref sidecar is unconverged", func(t *testing.T) {
		t.Parallel()
		for name, status := range map[string]factkeys.RetiredKeyBackfillConvergence{
			"alert only":  {AlertReconciliationUnconverged: true},
			"relref only": {RelationshipReferenceUnconverged: true},
			"both":        {AlertReconciliationUnconverged: true, RelationshipReferenceUnconverged: true},
		} {
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, nil))
			warnRetiredKeyBackfillConvergence(context.Background(), func(context.Context, statusstore.SQLQueryer) (factkeys.RetiredKeyBackfillConvergence, error) {
				return status, nil
			}, statusstore.SQLQueryer{}, logger)
			if !strings.Contains(buf.String(), "retired_key_backfill.unconverged_upgrade_detected") {
				t.Fatalf("%s: log missing unconverged_upgrade_detected:\n%s", name, buf.String())
			}
		}
	})

	t.Run("logs warning on probe error", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		warnRetiredKeyBackfillConvergence(context.Background(), func(context.Context, statusstore.SQLQueryer) (factkeys.RetiredKeyBackfillConvergence, error) {
			return factkeys.RetiredKeyBackfillConvergence{}, errors.New("probe boom")
		}, statusstore.SQLQueryer{}, logger)
		if !strings.Contains(buf.String(), "retired_key_backfill.convergence_probe_failed") {
			t.Fatalf("log missing convergence_probe_failed:\n%s", buf.String())
		}
	})
}
