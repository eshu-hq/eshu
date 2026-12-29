// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// AWSSSMHostBuildImpactFindingsBinding declares this package's verified reducer
// consumption of aws_ssm_host_application and aws_ssm_host_platform facts for
// host-application CPE matching, SSM inventory coherence, and host-SBOM
// anchoring. Build-time metadata only.
var AWSSSMHostBuildImpactFindingsBinding = contract.Bind(contract.Binding{
	ID:         "evaluate/evaluate_build_supply_chain_impact_findings_aws_ssm_host",
	FamilyID:   "aws_ssm_host",
	ReducerDir: "go/internal/reducer/supplychain/evaluate",
	Symbol:     "BuildSupplyChainImpactFindings",
	Kinds:      []string{"aws_ssm_host_application", "aws_ssm_host_platform"},
})

// ReducerDerivedSupplyChainConsumptionFromEnvelopeBinding declares this
// package's verified reducer consumption of
// reducer_package_consumption_correlation facts (issue #6629). Build-time
// metadata only.
var ReducerDerivedSupplyChainConsumptionFromEnvelopeBinding = contract.Bind(contract.Binding{
	ID:         "evaluate/evaluate_supply_chain_consumption_from_envelope",
	FamilyID:   "reducer_derived",
	ReducerDir: "go/internal/reducer/supplychain/evaluate",
	Symbol:     "SupplyChainConsumptionFromEnvelope",
	Kinds:      []string{"reducer_package_consumption_correlation"},
})
