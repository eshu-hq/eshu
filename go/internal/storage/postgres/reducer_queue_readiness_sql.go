// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"slices"
	"strings"

	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

const (
	readinessAcceptancePayloadEntityKey = "payload_entity_key"
	readinessAcceptanceScopePrefix      = "scope_prefix"

	readinessGateClassCloudResourceUID          = "cloud_resource_uid"
	readinessGateClassKubernetesWorkloadUID     = "kubernetes_workload_uid"
	readinessGateClassSecurityGroupReachability = "security_group_reachability"
	readinessGateClassEC2ScopePrefix            = "ec2_scope_prefix"

	awsResourceAcceptanceUnitPrefix = "aws_resource_materialization:"
)

// nonCountingReducerRetryFailureClasses lists the durable failure_class values a
// readiness-gate miss self-classifies with. A retrying row in one of these classes
// is deferred until its upstream phase or endpoint commits, not failing on its own
// merits, so it is exempt from the retry budget on BOTH the Go retry decision
// (isNonCountingReducerRetryFailureClass) and the SQL claim attempt-count CASE
// (reducerClaimAttemptCountCaseSQL). Derived from WaitingDeferralMap() so the
// waiting deferral map is the single source of truth (#12919).
var nonCountingReducerRetryFailureClasses = nonCountingReducerRetryFailureClassesFrom(WaitingDeferralMap())

func nonCountingReducerRetryFailureClassesFrom(entries []WaitingDeferral) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Counting {
			continue
		}
		out = append(out, entry.FailureClass)
	}
	return out
}

// IsNonCountingReducerRetryFailureClass reports whether failureClass is exempt
// from the reducer retry budget — a readiness-gate miss that is deferred until
// its upstream phase commits rather than failing on its own merits. It exposes
// the same predicate the internal claim path uses so a caller can assert, in
// lockstep, that a failure class it models as counting (for example
// cypher.GraphWriteTimeoutFailureClass in the Ifá saturation regression) has not
// been accidentally added to the exempt set — a drift that would make the real
// queue retry forever while a counting-assumption model dead-letters.
func IsNonCountingReducerRetryFailureClass(failureClass string) bool {
	return isNonCountingReducerRetryFailureClass(failureClass)
}

// NonCountingReducerRetryFailureClasses returns a copy of every failure class
// exempt from the reducer retry budget, in declaration order. It exists so a
// consumer that keeps its own per-class decision (the golden-corpus gate's
// pre-maintenance tolerated set) can assert in tests that it decided every
// class, including one added here later. The copy keeps callers from mutating
// the set the claim path derives its exemption from; storage/postgres stays
// its single owner.
func NonCountingReducerRetryFailureClasses() []string {
	return slices.Clone(nonCountingReducerRetryFailureClasses)
}

// reducerClaimAttemptCountCaseSQL renders the attempt_count assignment for the
// claim UPDATE: a retrying row whose failure_class is a non-counting readiness
// class keeps its attempt_count; every other claim increments it. The batch
// claim query (which also serves the single-item Claim) aliases the updated
// table as "work" and calls this helper so the exempt-class set has one source.
func reducerClaimAttemptCountCaseSQL() string {
	return "CASE\n" +
		"            WHEN work.status = 'retrying' AND " +
		reducerNonCountingFailureClassPredicateSQL("work") +
		" THEN work.attempt_count\n" +
		"            ELSE work.attempt_count + 1\n" +
		"        END"
}

// reducerNonCountingFailureClassPredicateSQL renders the disjunction matching any
// non-counting readiness failure class for the given row alias. The chained-OR
// equality form (rather than IN (...)) keeps each class as a discrete
// "alias.failure_class = '...'" predicate so callers and tests can assert one
// class at a time.
func reducerNonCountingFailureClassPredicateSQL(alias string) string {
	predicates := make([]string, 0, len(nonCountingReducerRetryFailureClasses))
	for _, class := range nonCountingReducerRetryFailureClasses {
		predicates = append(predicates, alias+".failure_class = '"+class+"'")
	}
	return "(" + strings.Join(predicates, " OR ") + ")"
}

func reducerClaimReadinessRequirementsCTE() string {
	return "reducer_claim_readiness_requirements(domain, keyspace, phase, acceptance_unit_source, acceptance_unit_prefix) AS (\n" +
		reducerClaimReadinessRequirementsSQL() +
		"\n)"
}

func reducerClaimReadinessDomainsCTE() string {
	return "reducer_claim_readiness_domains(domain, gate_class, acceptance_unit_source) AS (\n" +
		reducerClaimReadinessDomainsSQL() +
		"\n)"
}

// reducerClaimReadinessCTEs renders the CTEs the claim-time readiness gate
// reads: only reducer_claim_readiness_domains (#12918). The gate probes the
// materialized domain_readiness_gates table per gated domain, so the older
// reducer_claim_readiness_requirements values list is dead weight in every
// claim, funnel, and sweep statement. That list stays available through
// reducerClaimReadinessRequirementsCTE for the status blockage surface,
// which still enumerates per-keyspace requirements; the source-backpressure
// takeability probe only needs the gated domain set, so it reads
// reducer_claim_readiness_domains like the claim gate (#12919).
func reducerClaimReadinessCTEs() string {
	return reducerClaimReadinessDomainsCTE()
}

type reducerClaimReadinessRequirement struct {
	keyspace             phasecontract.Keyspace
	phase                phasecontract.Phase
	acceptanceUnitPrefix string
}

type reducerClaimReadinessSpec struct {
	domain               reducercontract.Domain
	gateClass            string
	acceptanceUnitSource string
	requirements         []reducerClaimReadinessRequirement
}

func cloudResourceReadinessSpec(domain reducercontract.Domain) reducerClaimReadinessSpec {
	return reducerClaimReadinessSpec{
		domain:               domain,
		gateClass:            readinessGateClassCloudResourceUID,
		acceptanceUnitSource: readinessAcceptancePayloadEntityKey,
		requirements: []reducerClaimReadinessRequirement{
			{keyspace: phasecontract.KeyspaceCloudResourceUID, phase: phasecontract.PhaseCanonicalNodesCommitted},
		},
	}
}

func kubernetesWorkloadReadinessSpec(domain reducercontract.Domain) reducerClaimReadinessSpec {
	return reducerClaimReadinessSpec{
		domain:               domain,
		gateClass:            readinessGateClassKubernetesWorkloadUID,
		acceptanceUnitSource: readinessAcceptancePayloadEntityKey,
		requirements: []reducerClaimReadinessRequirement{
			{keyspace: phasecontract.KeyspaceKubernetesWorkloadUID, phase: phasecontract.PhaseCanonicalNodesCommitted},
		},
	}
}

func ec2ScopePrefixReadinessSpec(domain reducercontract.Domain) reducerClaimReadinessSpec {
	return reducerClaimReadinessSpec{
		domain:               domain,
		gateClass:            readinessGateClassEC2ScopePrefix,
		acceptanceUnitSource: readinessAcceptanceScopePrefix,
		requirements: []reducerClaimReadinessRequirement{
			{
				keyspace:             phasecontract.KeyspaceCloudResourceUID,
				phase:                phasecontract.PhaseCanonicalNodesCommitted,
				acceptanceUnitPrefix: ec2InstanceNodeAcceptanceUnitPrefix,
			},
			{
				keyspace:             phasecontract.KeyspaceCloudResourceUID,
				phase:                phasecontract.PhaseCanonicalNodesCommitted,
				acceptanceUnitPrefix: awsResourceAcceptanceUnitPrefix,
			},
		},
	}
}

// reducerClaimReadinessSpecs is the single typed source of truth backing both
// reducerClaimReadinessDomainsSQL (claim-time domain_readiness_gates probe) and
// reducerClaimReadinessRequirementsSQL (status_blockage per-keyspace report)
// (#12919).
var reducerClaimReadinessSpecs = []reducerClaimReadinessSpec{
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
		domain:               reducercontract.DomainSecurityGroupReachabilityMaterialization,
		gateClass:            readinessGateClassSecurityGroupReachability,
		acceptanceUnitSource: readinessAcceptancePayloadEntityKey,
		requirements: []reducerClaimReadinessRequirement{
			{keyspace: phasecontract.KeyspaceSecurityGroupRuleUID, phase: phasecontract.PhaseCanonicalNodesCommitted},
			{keyspace: phasecontract.KeyspaceSecurityGroupEndpointUID, phase: phasecontract.PhaseCanonicalNodesCommitted},
			{keyspace: phasecontract.KeyspaceCloudResourceUID, phase: phasecontract.PhaseCanonicalNodesCommitted},
		},
	},
	ec2ScopePrefixReadinessSpec(reducercontract.DomainEC2UsesProfileMaterialization),
	ec2ScopePrefixReadinessSpec(reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization),
}

func reducerClaimReadinessDomainsSQL() string {
	rows := make([]string, 0, len(reducerClaimReadinessSpecs))
	for _, spec := range reducerClaimReadinessSpecs {
		rows = append(rows, fmt.Sprintf("        ('%s', '%s', '%s')",
			spec.domain, spec.gateClass, spec.acceptanceUnitSource))
	}
	return "    VALUES\n" + strings.Join(rows, ",\n")
}

func reducerClaimReadinessRequirementsSQL() string {
	rows := make([]string, 0, len(reducerClaimReadinessSpecs))
	for _, spec := range reducerClaimReadinessSpecs {
		for _, req := range spec.requirements {
			rows = append(rows, fmt.Sprintf("        ('%s', '%s', '%s', '%s', '%s')",
				spec.domain, req.keyspace, req.phase, spec.acceptanceUnitSource, req.acceptanceUnitPrefix))
		}
	}
	return "    VALUES\n" + strings.Join(rows, ",\n")
}

// reducerClaimReadinessGateSQL renders the claim-time readiness gate for one
// work row against the trigger-maintained domain_readiness_gates table
// (#11941): one covering primary-key lookup on
// (scope_id, generation_id, gate_class, gate_unit_id) INCLUDE (ready)
// AND ready = TRUE per gated domain.
func reducerClaimReadinessGateSQL(workAlias, requirementAlias, phaseAlias string) string {
	return reducerClaimReadinessGateForGenerationSQL(workAlias, workAlias+".generation_id", requirementAlias, phaseAlias)
}

// reducerClaimReadinessObservabilityExemptionSQL renders the #12876
// observability-only exemption for one work-row alias: the predicate is true
// when the readiness gate applies to the row at all. The claim gate and the
// status blockage surface share this one rendering so a pending
// observability-only intent is never claimable-but-reported-blocked (#12919).
func reducerClaimReadinessObservabilityExemptionSQL(workAlias string) string {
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

// reducerClaimReadinessGateForGenerationSQL renders the materialized readiness
// gate pinned to an arbitrary generation expression (#7664, #11941). The
// domain_readiness_gates table is maintained atomically by statement-level
// triggers on graph_projection_phase_state (migrations 415-416), collapsing
// multi-keyspace and dual-prefix requirements into a single covering PK probe
// across 4 equivalence classes.
//
// For observability_coverage_materialization, the cloud_resource_uid gate only
// applies to AWS/hybrid or unknown intents (reason <> 'observability source facts observed'
// AND entity_key NOT LIKE 'observability_topology:%') so observability-only
// scopes — both new observability_topology:<scope> rows and legacy pending
// rows with reason = 'observability source facts observed' — are immediately
// claimable without deadlocking on a CloudResource phase that never publishes,
// while empty or unknown entity_keys fail closed to gated (#12876).
func reducerClaimReadinessGateForGenerationSQL(workAlias, generationExpr, requirementAlias, phaseAlias string) string {
	return `NOT EXISTS (
          SELECT 1
          FROM reducer_claim_readiness_domains AS ` + requirementAlias + `
          WHERE ` + requirementAlias + `.domain = ` + workAlias + `.domain
            AND ` + reducerClaimReadinessObservabilityExemptionSQL(workAlias) + `
            AND NOT EXISTS (
                SELECT 1
                FROM domain_readiness_gates AS ` + phaseAlias + `
                WHERE ` + phaseAlias + `.scope_id = ` + workAlias + `.scope_id
                  AND ` + phaseAlias + `.generation_id = ` + generationExpr + `
                  AND ` + phaseAlias + `.gate_class = ` + requirementAlias + `.gate_class
                  AND ` + phaseAlias + `.gate_unit_id = ` + reducerClaimReadinessGateUnitSQL(workAlias, requirementAlias) + `
                  AND ` + phaseAlias + `.ready = TRUE
            )
      )`
}

func reducerClaimReadinessGateUnitSQL(workAlias, requirementAlias string) string {
	return strings.Join([]string{
		"CASE " + requirementAlias + ".acceptance_unit_source",
		"WHEN '" + readinessAcceptancePayloadEntityKey + "' THEN COALESCE(NULLIF(" + workAlias + ".payload->>'entity_key', ''), " + workAlias + ".scope_id)",
		"WHEN '" + readinessAcceptanceScopePrefix + "' THEN " + workAlias + ".scope_id",
		"ELSE " + workAlias + ".scope_id",
		"END",
	}, "\n                      ")
}

func reducerClaimReadinessAcceptanceUnitSQL(workAlias, requirementAlias string) string {
	return strings.Join([]string{
		"CASE " + requirementAlias + ".acceptance_unit_source",
		"WHEN '" + readinessAcceptancePayloadEntityKey + "' THEN COALESCE(NULLIF(" + workAlias + ".payload->>'entity_key', ''), " + workAlias + ".scope_id)",
		"WHEN '" + readinessAcceptanceScopePrefix + "' THEN " + requirementAlias + ".acceptance_unit_prefix || " + workAlias + ".scope_id",
		"ELSE " + workAlias + ".scope_id",
		"END",
	}, "\n                      ")
}
