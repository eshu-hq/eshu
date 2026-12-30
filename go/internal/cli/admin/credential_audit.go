// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
	identitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/identity"
)

// GovernanceAuditAppender records validation-safe governance audit events.
// It is structurally identical to the former query.GovernanceAuditAppender
// (append one batch of governanceaudit events); the durable store this
// package wires already satisfies it, so declaring it here drops the
// handler-package import without changing where retrieval and reset events
// land.
type GovernanceAuditAppender interface {
	Append(context.Context, []governanceaudit.Event) error
}

// Bootstrap admin credential CLI durable audit events (issue #4963
// acceptance criterion: "Bootstrap mode choice, generation, retrieval, and
// reset are durable audit events (values excluded)"). Retrieval and reset
// only ever happen through the `eshu admin initial-credential` /
// `reset-initial-credential` commands, whose logic this package holds, never
// through the API process, so their
// audit events live here rather than in
// the eshu-api satellite's bootstrap audit, which covers the two events the
// seeding process itself observes: mode choice and credential generation at
// startup. That file is in `package main` and cannot be imported, so the
// two sides stay separate implementations. Every event below carries only bounded metadata
// (event kind via ReasonCode, tenant/workspace, timestamp, and key_id via
// CorrelationID) — never the retrieved or regenerated plaintext password,
// recovery code, or sealed ciphertext. Reason codes follow the
// governanceaudit package's own bounded, lowercase snake_case, <=64-char
// format (governanceaudit.NormalizeEvent's validReasonCode).
const (
	bootstrapCredentialAuditReasonRetrieved      = "bootstrap_credential_retrieved"       // #nosec G101 -- audit reason-code label, not a credential value
	bootstrapCredentialAuditReasonRetrieveFailed = "bootstrap_credential_retrieve_failed" // #nosec G101 -- audit reason-code label, not a credential value
	bootstrapCredentialAuditReasonReset          = "bootstrap_credential_reset"           // #nosec G101 -- audit reason-code label, not a credential value
	bootstrapCredentialAuditReasonResetFailed    = "bootstrap_credential_reset_failed"    // #nosec G101 -- audit reason-code label, not a credential value
	setupAuditReasonReopened                     = "setup_reopened"                       // #nosec G101 -- audit reason-code label, not a credential value
	setupAuditReasonReopenDenied                 = "setup_reopen_denied"                  // #nosec G101 -- audit reason-code label, not a credential value
	setupAuditReasonReopenFailed                 = "setup_reopen_failed"                  // #nosec G101 -- audit reason-code label, not a credential value
)

// newAdminCredentialAuditAppender builds the durable governance-audit
// appender from the Postgres handle the caller supplies. appender is nil only when db
// is nil (defensive; every real call site always has an open connection),
// matching every other governance-audit call site in this codebase (see
// the eshu-api satellite's bootstrap audit's auditCoreBootstrapModeChoice), which
// never fails the primary operation because audit wiring is unavailable.
// Returns GovernanceAuditAppender, the CLI-local audit interface declared
// above: credential.go hashes with its own CLI-local identityHash, so no
// handler-package import remains in this package.
func newAdminCredentialAuditAppender(database db.ExecQueryer) GovernanceAuditAppender {
	if database == nil {
		return nil
	}
	store := auditstore.NewGovernanceAuditStore(database)
	return store
}

// auditBootstrapCredentialRetrieved records a retrieval attempt of the
// one-time bootstrap admin credential via `eshu admin initial-credential`,
// success or failure — mirroring the eshu-api satellite's bootstrap audit's
// auditCoreBootstrapCredentialGenerated, which audits both outcomes of its own
// operation, not only success. Retrieval is repeatable until the
// credential's first login consumes it, so that an attempt happened, when,
// and whether it succeeded must all be durably recorded (epic #4962
// acceptance criterion) — a failed attempt (already consumed, wrong DEK) is
// as security-relevant as a successful one. The command has no login/session
// of its own (go/cmd/eshu opens Postgres from ESHU_POSTGRES_DSN and resolves
// the data-encryption key, the same trust boundary as the API process
// itself), so there is no
// per-operator identity to attribute the event to; ActorClassSystem below
// reflects that honestly rather than fabricating an ActorIDHash
// NormalizeEvent would otherwise require for ActorClassOperator. keyID is
// "" on a failure that never resolved an envelope (not found, select error);
// a decrypt failure still carries the envelope's own keyID, since that much
// was read from the row before Open failed.
func auditBootstrapCredentialRetrieved(ctx context.Context, appender GovernanceAuditAppender, keyID string, retrieveErr error) {
	reason := bootstrapCredentialAuditReasonRetrieved
	decision := governanceaudit.DecisionAllowed
	if retrieveErr != nil {
		reason = bootstrapCredentialAuditReasonRetrieveFailed
		decision = governanceaudit.DecisionDenied
	}
	auditBootstrapCredentialCLIEvent(ctx, appender, reason, decision, keyID)
}

// auditBootstrapCredentialReset records a reset/regeneration attempt of the
// bootstrap admin credential via `eshu admin reset-initial-credential`,
// success or failure (see auditBootstrapCredentialRetrieved's doc comment
// for why both outcomes are audited). ResetInitialCredential calls this on
// every return, so keyID depends on how far the reset got: once Seal (and
// EnvelopeKeyID) succeeded it is the newly-sealed replacement envelope's key
// id — a later persistence failure still has a real key id to correlate
// against — while a failure before sealing carries the prior envelope's key
// id when blank-username recovery resolved one, and "" when no envelope was
// ever resolved (see resetInitialCredential's doc comment).
func auditBootstrapCredentialReset(ctx context.Context, appender GovernanceAuditAppender, keyID string, resetErr error) {
	reason := bootstrapCredentialAuditReasonReset
	decision := governanceaudit.DecisionAllowed
	if resetErr != nil {
		reason = bootstrapCredentialAuditReasonResetFailed
		decision = governanceaudit.DecisionDenied
	}
	auditBootstrapCredentialCLIEvent(ctx, appender, reason, decision, keyID)
}

// auditSetupReopened records a `setup_reopened` (allowed),
// `setup_reopen_denied` (refused by ESHU_AUTH_SETUP_REOPEN / --confirm), or
// `setup_reopen_failed` (store error) durable governance audit event for
// `eshu admin reopen-setup --confirm` (issue #12776). Unlike the fire-and-
// forget credential helpers above, this returns any audit-append error so the
// caller surfaces it instead of silently discarding an audit failure.
func auditSetupReopened(
	ctx context.Context,
	appender GovernanceAuditAppender,
	reason string,
	decision governanceaudit.Decision,
) error {
	if appender == nil {
		return nil
	}
	if err := appender.Append(ctx, []governanceaudit.Event{{
		Type:        governanceaudit.EventTypeBootstrap,
		ActorClass:  governanceaudit.ActorClassSystem,
		ScopeClass:  governanceaudit.ScopeClassAdmin,
		Decision:    decision,
		ReasonCode:  reason,
		OccurredAt:  time.Now().UTC(),
		TenantID:    identitystore.BootstrapAdminTenantID,
		WorkspaceID: identitystore.BootstrapAdminWorkspaceID,
	}}); err != nil {
		return fmt.Errorf("append governance audit event: %w", err)
	}
	return nil
}

// auditBootstrapCredentialCLIEvent appends one bounded, values-excluded
// audit event. Best-effort, fire-and-forget: matches every other
// governance-audit call site in this codebase, which never fails the
// primary CLI operation on an audit-append error.
func auditBootstrapCredentialCLIEvent(ctx context.Context, appender GovernanceAuditAppender, reason string, decision governanceaudit.Decision, keyID string) {
	if appender == nil {
		return
	}
	correlationID := ""
	if keyID != "" {
		correlationID = "key:" + strings.ToLower(strings.TrimSpace(keyID))
	}
	_ = appender.Append(ctx, []governanceaudit.Event{{
		Type:          governanceaudit.EventTypeBootstrap,
		ActorClass:    governanceaudit.ActorClassSystem,
		ScopeClass:    governanceaudit.ScopeClassAdmin,
		Decision:      decision,
		ReasonCode:    reason,
		CorrelationID: correlationID,
		OccurredAt:    time.Now().UTC(),
		TenantID:      identitystore.BootstrapAdminTenantID,
		WorkspaceID:   identitystore.BootstrapAdminWorkspaceID,
	}})
}
