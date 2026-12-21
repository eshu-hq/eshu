// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// SecurityAlertProjectScanningAlertsBinding declares this package's verified
// reducer consumption of the Code Scanning, Secret Scanning, and Scanning
// Coverage kinds (#12257, #13065). Build-time metadata only.
var SecurityAlertProjectScanningAlertsBinding = contract.Bind(contract.Binding{
	ID: "readmodel/readmodel_project_scanning_alerts", FamilyID: "security_alert",
	ReducerDir: "go/internal/reducer/supplychain/readmodel", Symbol: "ProjectScanningAlerts",
	Kinds: []string{
		"security_alert.code_scanning_alert",
		"security_alert.scanning_coverage",
		"security_alert.secret_scanning_alert",
	},
})

// SBOMAttestationProjectSBOMComponentsBinding declares this package's
// verified reducer consumption of SBOM document and component kinds
// (#12257). Build-time metadata only.
var SBOMAttestationProjectSBOMComponentsBinding = contract.Bind(contract.Binding{
	ID: "readmodel/readmodel_project_sbom_components", FamilyID: "sbom_attestation",
	ReducerDir: "go/internal/reducer/supplychain/readmodel", Symbol: "ProjectSBOMComponents",
	Kinds: []string{"sbom.component", "sbom.document"},
})

// CICDRunProjectCICDBinding declares this package's verified reducer
// consumption of CI run, deployment, and environment kinds (#12257).
// Build-time metadata only.
var CICDRunProjectCICDBinding = contract.Bind(contract.Binding{
	ID: "readmodel/readmodel_project_cicd", FamilyID: "ci_cd_run",
	ReducerDir: "go/internal/reducer/supplychain/readmodel", Symbol: "ProjectCICD",
	Kinds: []string{"ci.deployment_event", "ci.environment_observation", "ci.run"},
})
