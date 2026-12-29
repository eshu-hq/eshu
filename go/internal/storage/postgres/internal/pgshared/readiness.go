// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"fmt"
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
)

// Readiness acceptance sources and gate classes name the readiness
// gate inputs the claim path and status surface share.
const (
	ReadinessAcceptancePayloadEntityKey = "payload_entity_key"
	ReadinessAcceptanceScopePrefix      = "scope_prefix"

	ReadinessGateClassCloudResourceUID          = "cloud_resource_uid"
	ReadinessGateClassKubernetesWorkloadUID     = "kubernetes_workload_uid"
	ReadinessGateClassSecurityGroupReachability = "security_group_reachability"
	ReadinessGateClassEC2ScopePrefix            = "ec2_scope_prefix"

	awsResourceAcceptanceUnitPrefix = "aws_resource_materialization:"

	// EC2InstanceNodeAcceptanceUnitPrefix is the acceptance-unit prefix EC2
	// instance-node materialization records readiness under.
	EC2InstanceNodeAcceptanceUnitPrefix = "ec2_instance_node_materialization:"
)

// ReducerClaimReadinessRequirementsCTE renders the per-keyspace
// requirements CTE the status blockage surface enumerates.
func ReducerClaimReadinessRequirementsCTE() string {
	return "reducer_claim_readiness_requirements(domain, keyspace, phase, acceptance_unit_source, acceptance_unit_prefix) AS (\n" +
		ReducerClaimReadinessRequirementsSQL() +
		"\n)"
}

// ReducerClaimReadinessDomainsCTE renders the gated-domain CTE.
func ReducerClaimReadinessDomainsCTE() string {
	return "reducer_claim_readiness_domains(domain, gate_class, acceptance_unit_source) AS (\n" +
		ReducerClaimReadinessDomainsSQL() +
		"\n)"
}

// ReducerClaimReadinessCTEs renders the CTEs the claim-time readiness gate
// reads: only reducer_claim_readiness_domains. The gate probes the
// materialized domain_readiness_gates table per gated domain, so the older
// reducer_claim_readiness_requirements values list is dead weight in every
// claim, funnel, and sweep statement. That list stays available through
// ReducerClaimReadinessRequirementsCTE for the status blockage surface,
// which still enumerates per-keyspace requirements; the source-backpressure
// takeability probe only needs the gated domain set, so it reads
// reducer_claim_readiness_domains like the claim gate.
func ReducerClaimReadinessCTEs() string {
	return ReducerClaimReadinessDomainsCTE()
}

// ReducerClaimReadinessRequirement is one keyspace phase requirement
// of a readiness gate.
type ReducerClaimReadinessRequirement struct {
	Keyspace             phasecontract.Keyspace
	Phase                phasecontract.Phase
	AcceptanceUnitPrefix string
}

// ReducerClaimReadinessSpec is one domain readiness gate specification.
type ReducerClaimReadinessSpec struct {
	Domain               reducercontract.Domain
	GateClass            string
	AcceptanceUnitSource string
	Requirements         []ReducerClaimReadinessRequirement
}

func cloudResourceReadinessSpec(domain reducercontract.Domain) ReducerClaimReadinessSpec {
	return ReducerClaimReadinessSpec{
		Domain:               domain,
		GateClass:            ReadinessGateClassCloudResourceUID,
		AcceptanceUnitSource: ReadinessAcceptancePayloadEntityKey,
		Requirements: []ReducerClaimReadinessRequirement{
			{Keyspace: phasecontract.KeyspaceCloudResourceUID, Phase: phasecontract.PhaseCanonicalNodesCommitted},
		},
	}
}

func kubernetesWorkloadReadinessSpec(domain reducercontract.Domain) ReducerClaimReadinessSpec {
	return ReducerClaimReadinessSpec{
		Domain:               domain,
		GateClass:            ReadinessGateClassKubernetesWorkloadUID,
		AcceptanceUnitSource: ReadinessAcceptancePayloadEntityKey,
		Requirements: []ReducerClaimReadinessRequirement{
			{Keyspace: phasecontract.KeyspaceKubernetesWorkloadUID, Phase: phasecontract.PhaseCanonicalNodesCommitted},
		},
	}
}

func ec2ScopePrefixReadinessSpec(domain reducercontract.Domain) ReducerClaimReadinessSpec {
	return ReducerClaimReadinessSpec{
		Domain:               domain,
		GateClass:            ReadinessGateClassEC2ScopePrefix,
		AcceptanceUnitSource: ReadinessAcceptanceScopePrefix,
		Requirements: []ReducerClaimReadinessRequirement{
			{
				Keyspace:             phasecontract.KeyspaceCloudResourceUID,
				Phase:                phasecontract.PhaseCanonicalNodesCommitted,
				AcceptanceUnitPrefix: EC2InstanceNodeAcceptanceUnitPrefix,
			},
			{
				Keyspace:             phasecontract.KeyspaceCloudResourceUID,
				Phase:                phasecontract.PhaseCanonicalNodesCommitted,
				AcceptanceUnitPrefix: awsResourceAcceptanceUnitPrefix,
			},
		},
	}
}

// ReducerClaimReadinessSpecs is the single typed source of truth backing
// both ReducerClaimReadinessDomainsSQL (claim-time domain_readiness_gates
// probe) and ReducerClaimReadinessRequirementsSQL (status_blockage
// per-keyspace report).
var ReducerClaimReadinessSpecs = []ReducerClaimReadinessSpec{
	cloudResourceReadinessSpec(reducercontract.DomainAWSRelationshipMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainAWSCloudImageMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainCloudResourceOwnershipCorrelation),
	cloudResourceReadinessSpec(reducercontract.DomainTerraformStateCloudMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainAzureRelationshipMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainGCPRelationshipMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainWorkloadCloudRelationshipMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainObservabilityCoverageMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainIAMCanAssumeMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainIAMEscalationMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainIAMCanPerformMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainS3LogsToMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainS3ExternalPrincipalGrantMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainRDSPostureMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainIAMInstanceProfileRoleMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainEC2InternetExposureMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainEC2InstanceIdentityMaterialization),
	cloudResourceReadinessSpec(reducercontract.DomainS3InternetExposureMaterialization),
	kubernetesWorkloadReadinessSpec(reducercontract.DomainKubernetesCorrelationMaterialization),
	kubernetesWorkloadReadinessSpec(reducercontract.DomainKubernetesTopologyMaterialization),
	{
		Domain:               reducercontract.DomainSecurityGroupReachabilityMaterialization,
		GateClass:            ReadinessGateClassSecurityGroupReachability,
		AcceptanceUnitSource: ReadinessAcceptancePayloadEntityKey,
		Requirements: []ReducerClaimReadinessRequirement{
			{Keyspace: phasecontract.KeyspaceSecurityGroupRuleUID, Phase: phasecontract.PhaseCanonicalNodesCommitted},
			{Keyspace: phasecontract.KeyspaceSecurityGroupEndpointUID, Phase: phasecontract.PhaseCanonicalNodesCommitted},
			{Keyspace: phasecontract.KeyspaceCloudResourceUID, Phase: phasecontract.PhaseCanonicalNodesCommitted},
		},
	},
	ec2ScopePrefixReadinessSpec(reducercontract.DomainEC2UsesProfileMaterialization),
	ec2ScopePrefixReadinessSpec(reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization),
}

// ReducerClaimReadinessDomainsSQL renders the gated-domain VALUES list.
func ReducerClaimReadinessDomainsSQL() string {
	rows := make([]string, 0, len(ReducerClaimReadinessSpecs))
	for _, spec := range ReducerClaimReadinessSpecs {
		rows = append(rows, fmt.Sprintf("        ('%s', '%s', '%s')",
			spec.Domain, spec.GateClass, spec.AcceptanceUnitSource))
	}
	return "    VALUES\n" + strings.Join(rows, ",\n")
}

// ReducerClaimReadinessRequirementsSQL renders the per-keyspace
// requirements VALUES list.
func ReducerClaimReadinessRequirementsSQL() string {
	rows := make([]string, 0, len(ReducerClaimReadinessSpecs))
	for _, spec := range ReducerClaimReadinessSpecs {
		for _, req := range spec.Requirements {
			rows = append(rows, fmt.Sprintf("        ('%s', '%s', '%s', '%s', '%s')",
				spec.Domain, req.Keyspace, req.Phase, spec.AcceptanceUnitSource, req.AcceptanceUnitPrefix))
		}
	}
	return "    VALUES\n" + strings.Join(rows, ",\n")
}

// ReducerClaimReadinessGateSQL renders the claim-time readiness gate for
// one work row against the trigger-maintained domain_readiness_gates table:
// one covering primary-key lookup on (scope_id, generation_id, gate_class,
// gate_unit_id) INCLUDE (ready) AND ready = TRUE per gated domain.
func ReducerClaimReadinessGateSQL(workAlias, requirementAlias, phaseAlias string) string {
	return ReducerClaimReadinessGateForGenerationSQL(workAlias, workAlias+".generation_id", requirementAlias, phaseAlias)
}

// ReducerClaimReadinessObservabilityExemptionSQL renders the
// observability-only exemption for one work-row alias: the predicate is
// true when the readiness gate applies to the row at all. The claim gate
// and the status blockage surface share this one rendering so a pending
// observability-only intent is never claimable-but-reported-blocked.
func ReducerClaimReadinessObservabilityExemptionSQL(workAlias string) string {
	return strings.Join([]string{
		"(",
		fmt.Sprintf("                %s.domain <> 'observability_coverage_materialization'", workAlias),
		"                OR (",
		fmt.Sprintf("                    COALESCE(%s.payload->>'reason', '') <> 'observability source facts observed'", workAlias),
		fmt.Sprintf("                    AND COALESCE(NULLIF(%s.payload->>'entity_key', ''), %s.scope_id) NOT LIKE 'observability_topology:%%'", workAlias, workAlias),
		"                )",
		"            )",
	}, "\n")
}

// ReducerClaimReadinessGateForGenerationSQL renders the materialized
// readiness gate pinned to an arbitrary generation expression. The
// domain_readiness_gates table is maintained atomically by statement-level
// triggers on graph_projection_phase_state, collapsing multi-keyspace and
// dual-prefix requirements into a single covering PK probe across 4
// equivalence classes.
//
// For observability_coverage_materialization, the cloud_resource_uid gate
// only applies to AWS/hybrid or unknown intents (reason <> 'observability
// source facts observed' AND entity_key NOT LIKE
// 'observability_topology:%') so observability-only scopes are immediately
// claimable without deadlocking on a CloudResource phase that never
// publishes, while empty or unknown entity_keys fail closed to gated.
func ReducerClaimReadinessGateForGenerationSQL(workAlias, generationExpr, requirementAlias, phaseAlias string) string {
	return `NOT EXISTS (
          SELECT 1
          FROM reducer_claim_readiness_domains AS ` + requirementAlias + `
          WHERE ` + requirementAlias + `.domain = ` + workAlias + `.domain
            AND ` + ReducerClaimReadinessObservabilityExemptionSQL(workAlias) + `
            AND NOT EXISTS (
                SELECT 1
                FROM domain_readiness_gates AS ` + phaseAlias + `
                WHERE ` + phaseAlias + `.scope_id = ` + workAlias + `.scope_id
                  AND ` + phaseAlias + `.generation_id = ` + generationExpr + `
                  AND ` + phaseAlias + `.gate_class = ` + requirementAlias + `.gate_class
                  AND ` + phaseAlias + `.gate_unit_id = ` + ReducerClaimReadinessGateUnitSQL(workAlias, requirementAlias) + `
                  AND ` + phaseAlias + `.ready = TRUE
            )
      )`
}

// ReducerClaimReadinessGateUnitSQL renders the gate-unit expression.
func ReducerClaimReadinessGateUnitSQL(workAlias, requirementAlias string) string {
	return strings.Join([]string{
		"CASE " + requirementAlias + ".acceptance_unit_source",
		"WHEN '" + ReadinessAcceptancePayloadEntityKey + "' THEN COALESCE(NULLIF(" + workAlias + ".payload->>'entity_key', ''), " + workAlias + ".scope_id)",
		"WHEN '" + ReadinessAcceptanceScopePrefix + "' THEN " + workAlias + ".scope_id",
		"ELSE " + workAlias + ".scope_id",
		"END",
	}, "\n                      ")
}

// ReducerClaimReadinessAcceptanceUnitSQL renders the acceptance-unit
// expression.
func ReducerClaimReadinessAcceptanceUnitSQL(workAlias, requirementAlias string) string {
	return strings.Join([]string{
		"CASE " + requirementAlias + ".acceptance_unit_source",
		"WHEN '" + ReadinessAcceptancePayloadEntityKey + "' THEN COALESCE(NULLIF(" + workAlias + ".payload->>'entity_key', ''), " + workAlias + ".scope_id)",
		"WHEN '" + ReadinessAcceptanceScopePrefix + "' THEN " + requirementAlias + ".acceptance_unit_prefix || " + workAlias + ".scope_id",
		"ELSE " + workAlias + ".scope_id",
		"END",
	}, "\n                      ")
}
