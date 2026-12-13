// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"
	"log/slog"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func reconcileAuthorizationCatalog(
	ctx context.Context,
	identityDB db.ExecQueryer,
	logger *slog.Logger,
) error {
	tenantCount, err := pgstatus.NewIdentitySubjectStore(identityDB).ReconcileBuiltInAuthorizationCatalog(ctx)
	if err != nil {
		return fmt.Errorf("reconcile authorization catalog: %w", err)
	}
	if logger != nil {
		logger.InfoContext(ctx, "authorization catalog reconciliation complete",
			"tenant_count", tenantCount,
		)
	}
	return nil
}
