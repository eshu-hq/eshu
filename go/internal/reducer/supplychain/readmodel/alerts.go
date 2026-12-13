// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// ScanningAlertsRequest is one scope generation's scanning alert facts to
// project.
type ScanningAlertsRequest struct {
	ScopeID      string
	GenerationID string
	// Envelopes are the handler's loaded facts. Only Code Scanning and Secret
	// Scanning alert facts of this scope generation are projected.
	Envelopes []facts.Envelope
	// ResolveRepository maps an alert's decoded repository_id and
	// repository_name to the canonical repository:r_<hex> id the read-model
	// queries and scoped repository grants filter on (#12784). The handler
	// passes the same fail-closed resolver it builds for the alert graph. A
	// resolved alert is stored under the canonical id, with the raw provider
	// id kept on provider_repository_id and handed to the store as the
	// superseded alias to clean up; an unresolved or ambiguous alert keeps
	// its raw id. Nil keeps every decoded repository_id unchanged.
	ResolveRepository graphmodel.RepositoryResolver
}

// ScanningAlertFactKinds are the kinds ProjectScanningAlerts reads.
func ScanningAlertFactKinds() []string {
	return []string{facts.SecurityAlertCodeScanningAlertFactKind, facts.SecurityAlertSecretScanningAlertFactKind}
}

// ProjectScanningAlerts upserts the generation's scanning alerts, and deletes
// on tombstones, into security_scanning_alerts_current, keyed by the
// canonical repository id when req.ResolveRepository resolves one. Rows
// carry metadata only: the Secret Scanning decode is closed-world, so a
// payload carrying any undeclared key (a raw "secret" or "snippet") is
// quarantined whole, and this projector copies named metadata fields one by
// one.
func (p *Projector) ProjectScanningAlerts(ctx context.Context, req ScanningAlertsRequest) (Result, error) {
	if err := p.requireWriter("scanning alert"); err != nil {
		return Result{}, err
	}
	start := p.now()
	var result Result
	write := pgsupply.ScanningAlertWrite{ScopeID: req.ScopeID, GenerationID: req.GenerationID}
	repositories := newRepositoryCanonicalizer(req.ResolveRepository)
	for _, env := range ownEnvelopes(req.Envelopes, req.ScopeID, req.GenerationID, ScanningAlertFactKinds()...) {
		var (
			row pgsupply.ScanningAlert
			err error
		)
		if env.FactKind == facts.SecurityAlertCodeScanningAlertFactKind {
			row, err = codeScanningRow(env)
		} else {
			row, err = secretScanningRow(env)
		}
		if err == nil && row.AlertKey == "" {
			err = factdecode.BlankIdentityError(env.FactKind, "provider_alert_id")
		}
		if err == nil && row.RepositoryID == "" {
			err = factdecode.BlankIdentityError(env.FactKind, "repository_id")
		}
		if err != nil {
			if err := result.quarantine(pgsupply.TableSecurityScanningAlerts, env, err); err != nil {
				return Result{}, err
			}
			continue
		}
		repositories.canonicalizeRow(&row)
		if env.IsTombstone {
			write.Deletions = append(write.Deletions, pgsupply.ScanningAlertDeletion{Fence: row.Fence, ScanningAlertKey: pgsupply.ScanningAlertKey{
				AlertKind: row.AlertKind, Provider: row.Provider, RepositoryID: row.RepositoryID, AlertKey: row.AlertKey,
			}, SupersededRepositoryID: row.SupersededRepositoryID})
			continue
		}
		write.Alerts = append(write.Alerts, row)
	}
	result.Built = len(write.Alerts) + len(write.Deletions)
	result.Repositories = repositories.counts()
	tables := []string{pgsupply.TableSecurityScanningAlerts}
	if result.Built == 0 {
		p.record(ctx, "scanning_alerts", req.ScopeID, req.GenerationID, tables, result, p.now().Sub(start))
		return result, nil
	}
	written, err := p.Writer.UpsertScanningAlerts(ctx, write)
	if err != nil {
		return Result{}, err
	}
	result.WriteResult = written
	p.record(ctx, "scanning_alerts", req.ScopeID, req.GenerationID, tables, result, p.now().Sub(start))
	return result, nil
}

// alertKey is the provider alert id, else the provider alert number, else
// the collector's stable fact key.
func alertKey(env facts.Envelope, id *string, number *int64) string {
	numberText := ""
	if number != nil {
		numberText = strconv.FormatInt(*number, 10)
	}
	return firstNonBlank(deref(id), numberText, env.StableFactKey)
}

// providerOf is the payload provider, else the envelope's source system.
func providerOf(env facts.Envelope, provider *string) string {
	return firstNonBlank(deref(provider), env.SourceRef.SourceSystem)
}

func codeScanningRow(env facts.Envelope) (pgsupply.ScanningAlert, error) {
	alert, err := schemadecode.DecodeSecurityAlertCodeScanningAlert(env)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	created, err := parseOptionalTime(env.FactKind, "created_at", alert.CreatedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	updated, err := parseOptionalTime(env.FactKind, "updated_at", alert.UpdatedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	fixed, err := parseOptionalTime(env.FactKind, "fixed_at", alert.FixedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	dismissed, err := parseOptionalTime(env.FactKind, "dismissed_at", alert.DismissedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	closed := fixed
	if closed == nil {
		closed = dismissed
	}
	return pgsupply.ScanningAlert{
		Fence: fenceOf(env), AlertKind: pgsupply.AlertKindCodeScanning, Provider: providerOf(env, alert.Provider),
		RepositoryID: firstNonBlank(alert.RepositoryID), AlertKey: alertKey(env, alert.ProviderAlertID, alert.ProviderAlertNumber),
		FactID: env.FactID, ProviderRepositoryID: deref(alert.ProviderRepositoryID), RepositoryName: deref(alert.RepositoryName),
		ProviderAlertID: deref(alert.ProviderAlertID), ProviderAlertNumber: alert.ProviderAlertNumber,
		State: deref(alert.ProviderState), Severity: deref(alert.Severity), RuleID: firstNonBlank(alert.RuleID),
		RuleName: deref(alert.RuleName), RuleSeverity: deref(alert.RuleSeverity), CWEs: alert.CWEs,
		ToolName: deref(alert.ToolName), ToolVersion: deref(alert.ToolVersion), Category: deref(alert.Category),
		DismissedReason: deref(alert.DismissedReason), FilePath: deref(alert.FilePath),
		StartLine: alert.StartLine, EndLine: alert.EndLine, CommitSHA: deref(alert.CommitSHA), Ref: deref(alert.Ref),
		SourceURL: deref(alert.SourceURL), ProviderCreatedAt: created, ProviderUpdatedAt: updated, ClosedAt: closed,
	}, nil
}

func secretScanningRow(env facts.Envelope) (pgsupply.ScanningAlert, error) {
	alert, err := schemadecode.DecodeSecurityAlertSecretScanningAlert(env)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	created, err := parseOptionalTime(env.FactKind, "created_at", alert.CreatedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	updated, err := parseOptionalTime(env.FactKind, "updated_at", alert.UpdatedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	resolved, err := parseOptionalTime(env.FactKind, "resolved_at", alert.ResolvedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, err
	}
	return pgsupply.ScanningAlert{
		Fence: fenceOf(env), AlertKind: pgsupply.AlertKindSecretScanning, Provider: providerOf(env, alert.Provider),
		RepositoryID: firstNonBlank(alert.RepositoryID), AlertKey: alertKey(env, alert.ProviderAlertID, alert.ProviderAlertNumber),
		FactID: env.FactID, ProviderRepositoryID: deref(alert.ProviderRepositoryID), RepositoryName: deref(alert.RepositoryName),
		ProviderAlertID: deref(alert.ProviderAlertID), ProviderAlertNumber: alert.ProviderAlertNumber,
		State: deref(alert.ProviderState), SecretType: firstNonBlank(alert.SecretType),
		SecretTypeDisplayName: deref(alert.SecretTypeDisplayName), Validity: deref(alert.Validity),
		Resolution: deref(alert.Resolution), PushProtectionBypassed: alert.PushProtectionBypassed,
		PubliclyLeaked: alert.PubliclyLeaked, MultiRepo: alert.MultiRepo, LocationType: deref(alert.LocationType),
		FilePath: deref(alert.FilePath), StartLine: alert.StartLine, EndLine: alert.EndLine,
		CommitSHA: deref(alert.CommitSHA), SourceURL: deref(alert.SourceURL),
		ProviderCreatedAt: created, ProviderUpdatedAt: updated, ClosedAt: resolved,
	}, nil
}
