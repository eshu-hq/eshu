// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

// Supply-chain security_alert fact kinds added by eshu-sdk#110. The values are the exact
// dotted wire strings the collectors emit; they live in their own file so
// fact_kinds.go stays under the repository 500-line file cap.
const (
	// FactKindSecurityAlertCodeScanningAlert is the
	// "security_alert.code_scanning_alert" fact kind.
	FactKindSecurityAlertCodeScanningAlert = "security_alert.code_scanning_alert"
	// FactKindSecurityAlertSecretScanningAlert is the
	// "security_alert.secret_scanning_alert" fact kind. Its payload is
	// metadata only; see securityalertv1.SecretScanningAlert.
	FactKindSecurityAlertSecretScanningAlert = "security_alert.secret_scanning_alert"
	// FactKindSecurityAlertScanningCoverage is the
	// "security_alert.scanning_coverage" fact kind carrying per-(alert_kind,
	// provider) collection completeness verdicts (eshu-hq/eshu#13065).
	FactKindSecurityAlertScanningCoverage = "security_alert.scanning_coverage"
)
