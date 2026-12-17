// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"slices"
	"strings"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	dnscloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/dns"
	cloudownership "github.com/eshu-hq/eshu/go/internal/reducer/cloud/ownership"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/ec2blockkms"
	"github.com/eshu-hq/eshu/go/internal/reducer/ec2instance"
	"github.com/eshu-hq/eshu/go/internal/reducer/ec2usesprofile"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamescalation"
	"github.com/eshu-hq/eshu/go/internal/reducer/iaminstprofile"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	kubernetestopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/obscoverage"
	"github.com/eshu-hq/eshu/go/internal/reducer/rdsposture"
	"github.com/eshu-hq/eshu/go/internal/reducer/s3grant"
	"github.com/eshu-hq/eshu/go/internal/reducer/s3logsto"
	"github.com/eshu-hq/eshu/go/internal/reducer/secgroup"
	"github.com/eshu-hq/eshu/go/internal/reducer/secretsiam"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/reducer/servicecatalog"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
)

const (
	readinessAcceptancePayloadEntityKey = "payload_entity_key"
	readinessAcceptanceScopePrefix      = "scope_prefix"
)

// nonCountingReducerRetryFailureClasses lists the durable failure_class values a
// readiness-gate miss self-classifies with. A retrying row in one of these classes
// is deferred until its upstream phase or endpoint commits, not failing on its own
// merits, so it is exempt from the retry budget on BOTH the Go retry decision
// (isNonCountingReducerRetryFailureClass) and the SQL claim attempt-count CASE
// (reducerClaimAttemptCountCaseSQL). Counting it toward maxAttempts would
// dead-letter still-pending work that the succeeded-only reopen path
// (ReopenSucceeded / ReplayDomain) would never reopen. This is the single source
// both the Go and SQL claim paths derive from so the exempt set cannot drift
// between them.
var nonCountingReducerRetryFailureClasses = []string{
	secretsiam.SecretsIAMEndpointNotReadyFailureClass,
	kubernetescorrelation.KubernetesCorrelationNodesNotReadyFailureClass,
	// #12231: topology edges wait on the same KubernetesWorkload node phase.
	kubernetestopology.NodesNotReadyFailureClass,
	reducer.GCPRelationshipNodesNotReadyFailureClass,
	ec2instance.EC2InstanceIdentityNodesNotReadyFailureClass,
	// #5717: an ec2_instance_uses_ami edge deferred until the EC2 instance node
	// phase commits. Waiting on an upstream phase, not failing on its own
	// merits, so it must not erode the retry budget.
	reducer.AWSRelationshipEC2InstanceNodesNotReadyFailureClass,
	// #5709: a cross-scope consumer deferred until its declared producer scope
	// activates. Enrolled here so a retrying row in this class keeps its
	// attempt_count and is not dead-lettered while it waits. Produced by both
	// registered cross-scope consumers, ci_cd_run_correlation and
	// supply_chain_impact
	// (go/internal/reducer/crossscope/readiness_floor.go); the deferral is
	// bounded by elapsed time since the repair cycle began, so a producer scope
	// that never activates still converges instead of retrying forever.
	crossscope.ProducerNotReadyFailureClass,
	// #5848: aws_cloud_runtime_drift's own readiness-defer and insert-admission
	// classes. Both MUST be enrolled here, not just declared as constants next
	// to the error types that return them (go/internal/reducer/awscloud/aws_cloud_runtime_drift_readiness.go,
	// aws_cloud_runtime_drift_admission.go) -- a declared-but-unregistered class
	// is invisible to retryable()/reducerClaimAttemptCountCaseSQL and counts
	// toward maxAttempts exactly like an ordinary failure, which silently
	// falsifies the "never dead-letters a normal race" guarantee both error
	// types' own doc comments claim. Found by pre-PR review after this exact
	// gap shipped once already; TestReducerQueueFailDefersAWSCloudRuntime
	// DriftWriteSupersededPastAttemptBudget and
	// TestReducerQueueFailDefersAWSCloudRuntimeDriftStatePendingPastAttemptBudget
	// are the regression.
	awscloud.AWSCloudRuntimeDriftWriteSupersededFailureClass,
	awscloud.AWSCloudRuntimeDriftStatePendingFailureClass,
	// #7142: a supply_chain_impact write rejected at admission because a
	// fresher pass already admitted for the same (scope, generation). Enrolled
	// for the same reason as the AWS class above: a declared-but-unregistered
	// class counts toward maxAttempts like an ordinary failure and would
	// dead-letter an intent that merely lost a normal race, freezing stale
	// truth. TestReducerQueueFailDefersSupplyChainImpactWriteSupersededPast
	// AttemptBudget is the regression.
	supplychaincore.SupplyChainImpactWriteSupersededFailureClass,
	// #10880 PR-B2: a reducer-side read of the per-support table refused
	// because the supports backfill has not completed at this contract version
	// or the old-writer fence is not empty. The backfill takes hours on a large
	// install; a counting class would dead-letter the intent after about three
	// minutes and leave its scope's reconciliation, correlation or holder reopen
	// undone until a manual replay. TestReducerQueueFailDefersSupplyChainImpact
	// SupportsNotReadyPastAttemptBudget is the regression.
	supplychaincore.SupplyChainImpactSupportsNotReadyFailureClass,
	// #11943 Stage 2B-1: an asset-owned supply_chain_impact pass deferred while
	// vuln_catalog_index_v1 / asset_key_index_v1 backfill markers in
	// supply_chain_impact_catalog_asset_index_state are incomplete.
	supplychaincore.SupplyChainImpactCatalogAssetIndexNotReadyFailureClass,
	// #11327: a supply_chain_impact pass rolled back before its commit because the Go
	// evidence it loaded no longer names its go scope's active generation (a fence
	// retracted it or a successor activated), or its shared go-evidence lock timed
	// out behind a fence. Another actor's legitimate change caused it and the retry
	// reloads the evidence, so a counting class would spend attempts on a loop the
	// pass cannot cause. TestReducerQueueGoEvidenceChangedNeverSpendsAnAttempt is the
	// regression.
	supplychaincore.SupplyChainImpactGoEvidenceChangedFailureClass,
	// #10880 PR-C0: a finding-fact write the PR-C reject trigger refused
	// (SQLSTATE 55000, constraint fact_records_reject_supply_chain_impact_finding).
	// The pod runs an image older than the schema; a rollout clears it, and a
	// counting class would dead-letter every impact intent such a pod claims during
	// the roll. Nothing raises it until the trigger exists (PR-C2).
	// TestSupplyChainImpactFactWriteStoppedIsNonCounting is the regression.
	SupplyChainImpactFactWriteStoppedFailureClass,
	// #10411: an advisory_group_projection intent deferred until the
	// canonical winners watermark passes its enqueue time. The winners
	// maintainer rebuilds on a 30 s cadence, so the wait is a routine race,
	// not a defect in the intent; past the handler's 30-minute bound the
	// wait reclassifies to the counting stale class and dead-letters
	// visibly instead of hiding behind this exemption.
	advisorygroup.WinnersWatermarkNotReadyFailureClass,
	// #6887: the cloud-resource retract's admission-drain fence. The live-check
	// refuses to prove death while another scope's active-generation
	// cloud_inventory_admission item is nonterminal; under continuous
	// multi-scope ingest that is a routine race, so a counting trip would
	// dead-letter healthy node writes. TestReducerQueueFailDefersCloudAdmission
	// ReadinessPastAttemptBudget is the regression.
	reducer.CloudAdmissionNotReadyFailureClass,
	// #6923: the value-flow refresh singleton's input-liveness fence. The
	// fence refuses while any active-generation writer of the cloud-sink
	// chain (code_function_summary, code_call_materialization, workload,
	// workload-cloud-relationship, iam_can_perform, or aws_resource
	// materialization) or an open runs_in/invokes_cloud_action
	// shared-projection intent is nonterminal; under continuous ingest that
	// is a routine race, so a counting trip would dead-letter a singleton
	// that nothing but the next producer ACK reopens.
	// TestReducerQueueFailDefersValueFlowInputsReadinessPastAttemptBudget is
	// the regression.
	crossscope.ValueFlowInputsNotReadyFailureClass,
	// #5046: every remaining in-handler readiness-gate miss in the reducer.
	// The seventeen below all returned a Retryable() readiness error under a
	// class nothing here recognised, so their misses counted toward maxAttempts
	// exactly like an ordinary failure and could dead-letter a still-pending
	// intent -- the same gap #5848 closed for two classes and #5717 for one.
	//
	// Enumerating them is not the durable fix; the list drifted precisely
	// because nothing checked it, and the issue that prompted this named only
	// three of the seventeen. TestEveryReadinessFailureClassIsEnrolled
	// (reducer_queue_readiness_enrollment_test.go) parses internal/reducer with
	// go/ast and fails when a Retryable() readiness class is not registered
	// here, so the next one cannot be added silently. That guard found six of
	// the seventeen on its first run, after a hand sweep had already missed
	// them.
	awscloud.AWSCloudImageNodesNotReadyFailureClass,
	cloudownership.CloudResourceOwnershipNodesNotReadyFailureClass,
	dnscloud.DNSRecordNodesNotReadyFailureClass,
	tfstatecloud.TerraformStateCloudNodesNotReadyFailureClass,
	reducer.AWSRelationshipNodesNotReadyFailureClass,
	reducer.AzureRelationshipNodesNotReadyFailureClass,
	iamcan.IAMCanAssumeNodesNotReadyFailureClass,
	iamcan.IAMCanPerformNodesNotReadyFailureClass,
	iamescalation.IAMEscalationNodesNotReadyFailureClass,
	iaminstprofile.IAMInstanceProfileRoleNodesNotReadyFailureClass,
	obscoverage.ObservabilityCoverageNodesNotReadyFailureClass,
	rdsposture.RDSPostureNodesNotReadyFailureClass,
	secgroup.SecurityGroupReachabilityNodesNotReadyFailureClass,
	reducer.WorkloadCloudRelationshipNodesNotReadyFailureClass,
	// #6785: USES waiting on its WorkloadInstance endpoint and CAN_PERFORM
	// waiting on sibling-scope targets. Both are bounded by elapsed time since
	// the repair cycle began, not by this budget.
	workloadinstance.NotReadyFailureClass,
	iamcan.IAMCanPerformTargetNotReadyFailureClass,
	reducer.AWSRelationshipTargetNotReadyFailureClass,
	ec2blockkms.EC2BlockDeviceKMSPostureNodesNotReadyFailureClass,
	internetexposure.EC2InternetExposureNodesNotReadyFailureClass,
	ec2usesprofile.EC2UsesProfileNodesNotReadyFailureClass,
	s3grant.S3ExternalPrincipalGrantNodesNotReadyFailureClass,
	internetexposure.S3InternetExposureNodesNotReadyFailureClass,
	s3logsto.S3LogsToNodesNotReadyFailureClass,
	// #6184: cross-repo resolution deferred until backward evidence commits.
	// Waiting on upstream evidence, not failing on its own merits: counting
	// it would dead-letter a still-pending scope that nothing reopens, and
	// returning success instead would strand it with no resolved output.
	crossrepo.CrossRepoBackwardEvidenceNotReadyFailureClass,
	// #11875: cross-repo completion wake hit 55P03/40P01 row-lock contention
	// inside its 30-minute post-claim deferral bound. Enrolled here so
	// momentary contention does not burn the resolution item's attempt budget;
	// past 30 minutes crossrepo transitions to the counting
	// CompletionWakeLockContentionStaleFailureClass (deliberately NOT enrolled
	// here) so a genuinely wedged lock dead-letters visibly after 3 attempts.
	crossrepo.CompletionWakeLockContentionFailureClass,
	// #6184: deployable-unit correlation deferred until the scope's own
	// relationship generation activates. Evaluating on the partial
	// resolved set instead succeeds reduced and is never reopened.
	reducer.DeployableUnitCorrelationResolutionNotReadyFailureClass,
	reducer.DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass,
	// #6184: workload projection inputs deferred on the same fence. Without
	// it the loader merges the pinned own-scope read with an empty by-repos
	// read while the generation is retired-or-pending and workload
	// materialization succeeds on that partial input.
	reducer.WorkloadMaterializationResolutionNotReadyFailureClass,
	// #6686, #7916: a pending intent before first activation or a still-pending
	// successor to the active generation. NewGenerationFreshnessCheck defers it
	// until the projector's Ack activates the generation instead of acking it
	// succeeded as superseded. Waiting on that Ack is not a failure on the
	// intent's own merits; a generation that instead ends failed or superseded
	// makes the next attempt ack terminally, so the wait is bounded by the
	// projector's own lifecycle, not by this budget.
	reducercontract.GenerationActivationNotReadyFailureClass,
	// #6759: workload materialization deferred because a deployment-source
	// target (the deploy Repository node) is not yet committed by another
	// scope's repo_dependency write. A timing state, not a payload defect:
	// counting it dead-letters the intent when that lane runs slow, and a
	// dead letter is never reopened, so DEPLOYMENT_SOURCE is lost.
	reducer.WorkloadMaterializationDeploymentSourceTargetNotReadyFailureClass,
	// #7268: the shared-edge writer's target-presence guard deferring a
	// deployable_unit_edges batch whose endpoint Repository another scope has
	// not committed yet. The same timing state as #6759 on the sibling probe:
	// counting it dead-lettered deployable_unit_correlation and lost
	// CORRELATES_DEPLOYABLE_UNIT. DeployableUnitCorrelationHandler bounds the
	// wait by elapsed time since the repair cycle began, not by this budget.
	reducer.SharedEdgeTargetNotReadyFailureClass,
	// #7258: service catalog correlation deferred on the same corpus fence.
	// Its deployment and dependency families read resolved relationships by
	// repository; while a foreign scope's relationship generation is
	// retired-or-pending that read omits the scope's rows, and committing
	// the service generation from it reports spurious removed evidence that
	// nothing reopens. Counting the deferral would dead-letter the intent the
	// same way.
	servicecatalog.ServiceCatalogCorrelationResolutionNotReadyFailureClass,
	// #7816: service catalog correlation deferred while a correlated
	// repository's workload_materialization work is in flight at its active
	// generation. Reading runtime evidence then returns no WorkloadInstance
	// rows and commits an empty runtime family nothing reopens. Counting the
	// deferral would dead-letter the intent; the handler bounds the wait by
	// elapsed time past crossscope.ProducerReadinessMaxWait from each in-flight
	// repository's own producer last-workable time, not by this budget.
	servicecatalog.RuntimeNotReadyFailureClass,
	// #8827: security alert reconciliation deferred while the
	// supply_chain_impact work of the same scope generation is in flight. The
	// reconciliation can only match an alert once its producer wrote an impact
	// finding; counting the wait let the handler reach its own attempt cap and
	// write unmatched rows although impact evidence was about to exist. The
	// handler bounds the wait by elapsed time past
	// crossscope.ProducerReadinessMaxWait from the producer row's last-workable
	// time, not by this budget (the freeze also freezes the handler's cap).
	securityalert.ImpactNotReadyFailureClass,
	// #11105: supply_chain_impact deferred while the sbom_attestation_attachment
	// work of the same scope generation is in flight. The pass reads the
	// attachment fact its sibling writes and nothing re-runs it after a late
	// attachment commit, so it waits instead of publishing without it. The
	// handler bounds the wait by elapsed time past
	// crossscope.ProducerReadinessMaxWait from the attachment row's
	// last-workable time, not by this budget.
	supplychaincore.SBOMAttachmentNotReadyFailureClass,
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

func reducerClaimReadinessDomainsSQL() string {
	return `    VALUES
        ('aws_relationship_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('aws_cloud_image_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('cloud_resource_ownership_correlation', 'cloud_resource_uid', 'payload_entity_key'),
        ('terraform_state_cloud_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('azure_relationship_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('gcp_relationship_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('workload_cloud_relationship_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('observability_coverage_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('iam_can_assume_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('iam_escalation_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('iam_can_perform_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('s3_logs_to_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('s3_external_principal_grant_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('rds_posture_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('iam_instance_profile_role_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('ec2_internet_exposure_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('ec2_instance_identity_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('s3_internet_exposure_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('kubernetes_correlation_materialization', 'kubernetes_workload_uid', 'payload_entity_key'),
        ('kubernetes_topology_materialization', 'kubernetes_workload_uid', 'payload_entity_key'),
        ('security_group_reachability_materialization', 'security_group_reachability', 'payload_entity_key'),
        ('ec2_uses_profile_materialization', 'ec2_scope_prefix', 'scope_prefix'),
        ('ec2_block_device_kms_posture_materialization', 'ec2_scope_prefix', 'scope_prefix')`
}

func reducerClaimReadinessRequirementsSQL() string {
	return `    VALUES
        ('aws_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('aws_cloud_image_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('cloud_resource_ownership_correlation', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('terraform_state_cloud_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('azure_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('gcp_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('workload_cloud_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('observability_coverage_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_can_assume_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_escalation_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_can_perform_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_logs_to_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_external_principal_grant_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('rds_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_instance_profile_role_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_internet_exposure_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_instance_identity_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_internet_exposure_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('kubernetes_correlation_materialization', 'kubernetes_workload_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('kubernetes_topology_materialization', 'kubernetes_workload_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'security_group_rule_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'security_group_endpoint_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_uses_profile_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'ec2_instance_node_materialization:'),
        ('ec2_uses_profile_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'aws_resource_materialization:'),
        ('ec2_block_device_kms_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'ec2_instance_node_materialization:'),
        ('ec2_block_device_kms_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'aws_resource_materialization:')`
}

// reducerClaimReadinessGateSQL renders the claim-time readiness gate for one
// work row against the trigger-maintained domain_readiness_gates table
// (#11941): one covering primary-key lookup on
// (scope_id, generation_id, gate_class, gate_unit_id) INCLUDE (ready)
// AND ready = TRUE per gated domain.
func reducerClaimReadinessGateSQL(workAlias, requirementAlias, phaseAlias string) string {
	return reducerClaimReadinessGateForGenerationSQL(workAlias, workAlias+".generation_id", requirementAlias, phaseAlias)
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
