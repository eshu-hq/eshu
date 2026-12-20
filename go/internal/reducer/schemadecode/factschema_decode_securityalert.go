// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"github.com/eshu-hq/eshu-sdk/factschema"
	securityalertv1 "github.com/eshu-hq/eshu-sdk/factschema/securityalert/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// DecodeSecurityAlertRepositoryAlert decodes one security_alert.repository_alert
// envelope into the typed securityalertv1.RepositoryAlert struct through the
// contracts seam, returning a self-classifying *factDecodeError when the
// payload is missing its required repository_id field or is otherwise
// malformed.
//
// It is the single decode site for the security_alert.repository_alert kind on
// the reducer side. Both consumers of this fact kind decode through here:
// ExtractProviderSecurityAlerts (feeding the security-alert reconciliation read
// surface via BuildSecurityAlertReconciliations, and the supply-chain-impact
// seeder via appendSecurityAlertImpactFindings). A missing required field is
// routed through partitionDecodeFailures so it dead-letters as a per-fact
// input_invalid quarantine rather than a silent blank-repository reconciliation
// row or an empty-identity impact finding — on both consumers.
func DecodeSecurityAlertRepositoryAlert(env facts.Envelope) (securityalertv1.RepositoryAlert, error) {
	alert, err := factschema.DecodeSecurityAlertRepositoryAlert(FactschemaEnvelope(env))
	if err != nil {
		return securityalertv1.RepositoryAlert{}, factdecode.NewFactDecodeError(factschema.FactKindSecurityAlertRepositoryAlert, err)
	}
	return alert, nil
}

// DecodeSecurityAlertCodeScanningAlert decodes one
// security_alert.code_scanning_alert envelope into the typed
// securityalertv1.CodeScanningAlert struct through the contracts seam. A
// missing required repository_id or rule_id returns a self-classifying
// *factDecodeError, so the supply-chain scanning-alert read-model projector
// quarantines the fact as input_invalid instead of writing a blank-identity
// row.
func DecodeSecurityAlertCodeScanningAlert(env facts.Envelope) (securityalertv1.CodeScanningAlert, error) {
	alert, err := factschema.DecodeSecurityAlertCodeScanningAlert(FactschemaEnvelope(env))
	if err != nil {
		return securityalertv1.CodeScanningAlert{}, factdecode.NewFactDecodeError(factschema.FactKindSecurityAlertCodeScanningAlert, err)
	}
	return alert, nil
}

// DecodeSecurityAlertSecretScanningAlert decodes one
// security_alert.secret_scanning_alert envelope into the typed, metadata-only
// securityalertv1.SecretScanningAlert struct. The struct declares no raw
// secret field; a missing required repository_id or secret_type returns a
// self-classifying *factDecodeError for per-fact quarantine.
func DecodeSecurityAlertSecretScanningAlert(env facts.Envelope) (securityalertv1.SecretScanningAlert, error) {
	alert, err := factschema.DecodeSecurityAlertSecretScanningAlert(FactschemaEnvelope(env))
	if err != nil {
		return securityalertv1.SecretScanningAlert{}, factdecode.NewFactDecodeError(factschema.FactKindSecurityAlertSecretScanningAlert, err)
	}
	return alert, nil
}

// DecodeSecurityAlertScanningCoverage decodes one
// security_alert.scanning_coverage envelope into the typed, metadata-only
// securityalertv1.ScanningCoverage struct (#13065). Closed-world on major 1;
// undeclared keys, blank/invalid required fields, or a negative alert_count
// return a self-classifying *factDecodeError for per-fact quarantine.
func DecodeSecurityAlertScanningCoverage(env facts.Envelope) (securityalertv1.ScanningCoverage, error) {
	coverage, err := factschema.DecodeSecurityAlertScanningCoverage(FactschemaEnvelope(env))
	if err != nil {
		return securityalertv1.ScanningCoverage{}, factdecode.NewFactDecodeError(factschema.FactKindSecurityAlertScanningCoverage, err)
	}
	return coverage, nil
}
