// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"log/slog"
	"time"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// WarnIfRetiredKeyBackfillsUnconverged runs the bounded convergence check for
// the retired alert-reconciliation and relationship-reference key backfills
// (#12922) at reducer startup and emits a structured warning if either
// sidecar is unconverged after a skipped intermediate upgrade.
func WarnIfRetiredKeyBackfillsUnconverged(ctx context.Context, queryer statusstore.SQLQueryer, logger *slog.Logger) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	warnRetiredKeyBackfillConvergence(probeCtx, func(ctx context.Context, q statusstore.SQLQueryer) (factkeys.RetiredKeyBackfillConvergence, error) {
		return factkeys.CheckRetiredKeyBackfillConvergence(ctx, q)
	}, queryer, logger)
}

// warnRetiredKeyBackfillConvergence logs the convergence probe outcome: a
// warning on probe failure, and a loud warning naming the required upgrade
// hop when either retired sidecar still has unconverged rows.
func warnRetiredKeyBackfillConvergence(
	ctx context.Context,
	check func(context.Context, statusstore.SQLQueryer) (factkeys.RetiredKeyBackfillConvergence, error),
	queryer statusstore.SQLQueryer,
	logger *slog.Logger,
) {
	if logger == nil {
		return
	}
	status, err := check(ctx, queryer)
	if err != nil {
		logger.Warn("retired key backfill convergence probe failed at startup",
			telemetry.EventAttr("retired_key_backfill.convergence_probe_failed"),
			"error", err.Error(),
		)
		return
	}
	if status.AlertReconciliationUnconverged || status.RelationshipReferenceUnconverged {
		logger.Warn("unconverged retired key sidecar detected; upgrade through a pre-retirement release that completes security_alert_reconciliation_keys_v1 and relationship_reference_candidate_keys_v3 before serving unconditional keyed reads",
			telemetry.EventAttr("retired_key_backfill.unconverged_upgrade_detected"),
			"alert_reconciliation_unconverged", status.AlertReconciliationUnconverged,
			"relationship_reference_unconverged", status.RelationshipReferenceUnconverged,
		)
	}
}
