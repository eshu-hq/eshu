// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/auth/declarative"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
)

// reconcileDeclarativeProviders runs the declarative identity-provider
// reconciler (#12777) once per startup. wireAPI calls it after
// reconcileAuthorizationCatalog, seedInitialAdmin, and the provider-secret
// keyring are in place, so declared group-to-role mappings resolve against
// seeded catalog roles and secrets seal under the same DEK every other
// provider-config write uses. With ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE
// unset it returns immediately and the deployment stays in local-user
// mode.
func reconcileDeclarativeProviders(
	ctx context.Context,
	identityDB db.ExecQueryer,
	getenv func(string) string,
	keyring *secretcrypto.Keyring,
	logger *slog.Logger,
	auditAppender query.GovernanceAuditAppender,
) error {
	if strings.TrimSpace(getenv(declarative.FileEnv)) == "" {
		return nil
	}
	tracer := otel.Tracer(telemetry.DefaultSignalName)
	ctx, span := tracer.Start(ctx, "auth.declarative_reconcile")
	defer span.End()

	store := pgstatus.NewIdentitySubjectStore(identityDB)
	store.SetProviderSecretKeyring(keyring)
	reconciler := &declarative.Reconciler{
		Store:   store,
		Keyring: keyring,
		Logger:  logger,
	}
	if auditAppender != nil {
		reconciler.Audit = auditAppender
	}
	if _, err := reconciler.ReconcileFromEnv(ctx, getenv); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("reconcile declarative auth providers: %w", err)
	}
	return nil
}
