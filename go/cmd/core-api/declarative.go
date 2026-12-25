// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/auth/declarative"
	"github.com/eshu-hq/eshu/go/internal/core/bootstrapauth"
	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
)

// seedCoreIdentities runs the two ordered identity startup stages both
// serving modes share: bootstrap admin seeding (which reconciles the
// built-in authorization catalog first), then declarative provider
// reconciliation, whose group-to-role mappings resolve against those
// seeded catalog roles.
func seedCoreIdentities(
	ctx context.Context,
	rawDB *sql.DB,
	getenv func(string) string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	appender bootstrapauth.GovernanceAuditAppender,
) error {
	identityDB := db.ExecQueryer(pgstatus.SQLDB{DB: rawDB})
	if err := SeedCoreAdminBootstrap(ctx, identityDB, getenv, instruments, logger, appender); err != nil {
		return fmt.Errorf("seed initial admin: %w", err)
	}
	return reconcileCoreDeclarativeProviders(ctx, identityDB, getenv, logger, appender)
}

// reconcileCoreDeclarativeProviders runs the declarative identity-provider
// reconciler (#12777) once per startup, after SeedCoreAdminBootstrap has
// reconciled the built-in authorization catalog and seeded the bootstrap
// admin, so declared group-to-role mappings resolve against seeded roles.
// With ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE unset it returns immediately
// and the deployment stays in local-user mode; the keyring is not even
// read in that case, so an unrelated DEK problem cannot change behavior
// for deployments that never opted in.
func reconcileCoreDeclarativeProviders(
	ctx context.Context,
	identityDB db.ExecQueryer,
	getenv func(string) string,
	logger *slog.Logger,
	auditAppender bootstrapauth.GovernanceAuditAppender,
) error {
	if strings.TrimSpace(getenv(declarative.FileEnv)) == "" {
		return nil
	}
	tracer := otel.Tracer(telemetry.DefaultSignalName)
	ctx, span := tracer.Start(ctx, "auth.declarative_reconcile")
	defer span.End()

	keyring, err := secretcrypto.KeyringFromEnv(getenv)
	if errors.Is(err, secretcrypto.ErrKeyNotConfigured) {
		// A nil keyring is handed to the reconciler, which fails closed
		// with an actionable error if the file enables any provider and
		// stays a no-op when it enables none.
		keyring = nil
	} else if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("configure declarative provider secret keyring: %w", err)
	}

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
