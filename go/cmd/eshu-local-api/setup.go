// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/core/auth"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newPostgresSetupAdapter builds the core-owned Postgres setup admission
// implementation (epic #4962, issue #4965).
// keyring is the same DEK-backed secretcrypto.Keyring used for provider-config
// secrets (providerSecretKeyring in wireAPI) — it is the identical
// ESHU_AUTH_SECRET_ENC_KEY(_FILE) material seed_initial_admin.go seals the
// bootstrap credential envelope with, so no second keyring load is needed. A
// nil keyring (DEK unconfigured) is not fatal here: VerifyBootstrapCredential
// fails closed and SetupNeeded still answers correctly from the row's
// existence alone.
func newPostgresSetupAdapter(
	rawDB *sql.DB,
	keyring *secretcrypto.Keyring,
	instruments *telemetry.Instruments,
) *postgresSetupAdapter {
	var identityDB db.ExecQueryer
	if rawDB != nil {
		identityDB = pgstorage.SQLDB{DB: rawDB}
		if instruments != nil {
			identityDB = &pgstorage.InstrumentedDB{
				Inner:       identityDB,
				Tracer:      otel.Tracer(telemetry.DefaultSignalName),
				Instruments: instruments,
				StoreName:   "identity_setup_wizard",
			}
		}
	}
	return &postgresSetupAdapter{
		store:       pgstorage.NewIdentitySubjectStore(identityDB),
		keyring:     keyring,
		instruments: instruments,
	}
}

// newSetupHandler wires the first-run setup wizard (epic #4962, issue #4965)
// through the versioned #8872 setup admission contract, not a *sql.DB writer
// handle: the caller binds the core-owned admission implementation and the
// handler carries the port. Callers pass untyped nil for absent; a typed-nil
// port implementation of any dynamic type is unwrapped to nil here, since a
// typed nil would otherwise hide from the handler's ready check.
func newSetupHandler(
	setupAdmission query.SetupAdmission,
	rawDB *sql.DB,
	instruments *telemetry.Instruments,
	governanceAudit query.GovernanceAuditSummaryReader,
	cookieSecureMode query.CookieSecureMode,
	bootstrapMode string,
) *query.SetupHandler {
	setupAdmission = unwrapNilAdmissionPort(setupAdmission)
	return &query.SetupHandler{
		Store:         setupAdmission,
		Sessions:      newBrowserSessionStore(rawDB, instruments),
		Audit:         adminRecoveryAuditAppender(governanceAudit),
		Instruments:   instruments,
		CookieSecure:  cookieSecureMode,
		BootstrapMode: bootstrapMode,
	}
}

func wireLocalSetupHandler(
	getenv func(string) string,
	rawDB *sql.DB,
	keyring *secretcrypto.Keyring,
	instruments *telemetry.Instruments,
	governanceAudit query.GovernanceAuditSummaryReader,
	cookieSecureMode query.CookieSecureMode,
) (*query.SetupHandler, error) {
	bootstrapMode, err := loadAuthBootstrapMode(getenv)
	if err != nil {
		return nil, err
	}
	setupTokenVerifier, err := auth.LoadSetupTokenVerifier(getenv)
	if err != nil {
		return nil, err
	}
	handler := newSetupHandler(
		newPostgresSetupAdapter(rawDB, keyring, instruments),
		rawDB, instruments, governanceAudit, cookieSecureMode, bootstrapMode,
	)
	handler.SetupTokenVerifier = setupTokenVerifier
	return handler, nil
}

type postgresSetupAdapter struct {
	store       *pgstorage.IdentitySubjectStore
	keyring     *secretcrypto.Keyring
	instruments *telemetry.Instruments
}

var _ query.SetupAdmission = (*postgresSetupAdapter)(nil)

func (a *postgresSetupAdapter) SetupNeeded(ctx context.Context) (bool, error) {
	return a.store.SetupNeeded(ctx, pgstorage.BootstrapAdminTenantID, pgstorage.BootstrapAdminWorkspaceID)
}

func (a *postgresSetupAdapter) SetupClaimOpen(ctx context.Context) (bool, error) {
	return a.store.SetupClaimOpen(ctx, pgstorage.BootstrapAdminTenantID, pgstorage.BootstrapAdminWorkspaceID)
}

// VerifyBootstrapCredential opens the sealed bootstrap credential envelope
// and compares the submitted plaintext in constant time. It never
// distinguishes "no credential", "already consumed", "wrong key", or "wrong
// password" to the caller — all of them return ok=false, err=nil — so a
// wrong guess against the exposed claim endpoint cannot be used to probe
// instance state.
func (a *postgresSetupAdapter) VerifyBootstrapCredential(ctx context.Context, username, password string) (bool, error) {
	if a.keyring == nil {
		return false, errors.New("bootstrap credential decryption key is not configured")
	}
	cred, found, err := a.store.SelectBootstrapCredential(ctx, pgstorage.BootstrapAdminTenantID, pgstorage.BootstrapAdminWorkspaceID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	aad := pgstorage.BootstrapCredentialAAD(pgstorage.BootstrapAdminTenantID, pgstorage.BootstrapAdminWorkspaceID)
	plaintext, err := a.keyring.Open(cred.SealedCredential, aad)
	recordAuthSecretOpenResult(ctx, a.instruments, err)
	if err != nil {
		return false, nil
	}
	var payload bootstrapCredentialPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return false, nil
	}
	usernameMatch := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(username)), []byte(payload.Username)) == 1
	passwordMatch := subtle.ConstantTimeCompare([]byte(password), []byte(payload.Password)) == 1
	return usernameMatch && passwordMatch, nil
}

func (a *postgresSetupAdapter) ResolveSetupOwner(ctx context.Context) (query.SetupOwner, error) {
	userID, subjectIDHash, err := a.store.ResolveBootstrapCredentialOwner(
		ctx, pgstorage.BootstrapAdminTenantID, pgstorage.BootstrapAdminWorkspaceID,
	)
	if err != nil {
		return query.SetupOwner{}, err
	}
	return query.SetupOwner{
		UserID:        userID,
		SubjectIDHash: subjectIDHash,
		TenantID:      pgstorage.BootstrapAdminTenantID,
		WorkspaceID:   pgstorage.BootstrapAdminWorkspaceID,
	}, nil
}

func (a *postgresSetupAdapter) UpdateSetupAdmin(ctx context.Context, update query.SetupAdminUpdate) error {
	err := a.store.UpdateSetupAdmin(ctx, pgstorage.SetupAdminUpdate{
		TenantID:             update.TenantID,
		WorkspaceID:          update.WorkspaceID,
		CurrentSubjectIDHash: update.CurrentSubjectIDHash,
		NewSubjectIDHash:     update.NewSubjectIDHash,
		NewProfileHandleHash: update.NewProfileHandleHash,
		Password: pgstorage.LocalIdentityPasswordReset{
			UserID:                 update.Password.UserID,
			CredentialID:           update.Password.CredentialID,
			PasswordHash:           update.Password.PasswordHash,
			PasswordAlgorithm:      update.Password.PasswordAlgorithm,
			PasswordParametersHash: update.Password.PasswordParametersHash,
			ResetAt:                update.Password.ResetAt,
		},
	})
	if err != nil {
		switch {
		case errors.Is(err, pgstorage.ErrLocalIdentityUsernameConflict):
			return query.ErrSetupUsernameConflict
		case errors.Is(err, pgstorage.ErrSetupAlreadyCompleted):
			return query.ErrSetupAlreadyCompleted
		case errors.Is(err, pgstorage.ErrSetupCredentialsConsumed):
			return query.ErrSetupCredentialsConsumed
		default:
			return err
		}
	}
	return nil
}

// CompleteSetupMFA delegates to the postgres store's atomic MFA-rotate +
// credential-consume/seal critical section (identity_setup_completion.go,
// #4990, #12776). completed is false, with no error, when a concurrent caller
// already completed setup first — callers MUST treat that as a clean
// rejection, not a transport error, and MUST NOT retry the mutation.
func (a *postgresSetupAdapter) CompleteSetupMFA(ctx context.Context, in query.CompleteSetupMFAInput) (bool, error) {
	return a.store.CompleteSetupMFA(ctx, pgstorage.CompleteSetupMFAInput{
		TenantID:      in.TenantID,
		WorkspaceID:   in.WorkspaceID,
		SubjectIDHash: in.SubjectIDHash,
		DeferSeal:     in.DeferSeal,
		MFA: pgstorage.LocalIdentityMFAReset{
			UserID:              in.UserID,
			MFAFactorID:         in.MFAFactorID,
			MFAFactorKind:       in.MFAFactorKind,
			MFACredentialHandle: in.MFACredentialHandle,
			RecoveryCodeHashes:  append([]string(nil), in.RecoveryCodeHashes...),
			ResetAt:             in.Now,
		},
	})
}

func (a *postgresSetupAdapter) CompleteSetup(ctx context.Context, completedAt time.Time) (bool, error) {
	return a.store.CompleteSetup(ctx, pgstorage.BootstrapAdminTenantID, pgstorage.BootstrapAdminWorkspaceID, completedAt)
}

// recordAuthSecretOpenResult records one eshu_dp_auth_secret_open_total
// observation. It never attaches plaintext, ciphertext, or key material —
// only the bounded operation name and success/error result, mirroring
// recordAuthSecretSealResult in seed_initial_admin_helpers.go.
func recordAuthSecretOpenResult(ctx context.Context, instruments *telemetry.Instruments, err error) {
	if instruments == nil || instruments.AuthSecretOpenTotal == nil {
		return
	}
	result := "success"
	if err != nil {
		result = "error"
	}
	instruments.AuthSecretOpenTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String(telemetry.MetricDimensionOperation, "onetime_admin_credential"),
		attribute.String(telemetry.MetricDimensionResult, result),
	))
}
