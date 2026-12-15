// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graphowner"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/taint"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	"github.com/eshu-hq/eshu/go/internal/reducer/obscoverage"
	"github.com/eshu-hq/eshu/go/internal/reducer/secgroup"
	cloudsecurityfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	toxiccombo "github.com/eshu-hq/eshu/go/internal/reducer/toxic/combo"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/ec2"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/exposure"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/iam"
	iambroad "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/iam/broad"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/image"
	awslogs "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/logs"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/rds"
	awsrelationship "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/s3"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/group"
	awslateral "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/lateral"
	awstoxic "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/toxic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/ssm"
	azurerelationship "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/azure/relationship"
	dnscypher "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/dns"
	gcprelationship "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/gcp/relationship"
	cloudownershipcypher "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/ownership"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/resource"
	cypherfinding "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/security/finding"
	tfstatecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/tfstate"
	cloudflarecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloudflare"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	documentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
	incidentfindingwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incidentfinding"
	supplychainwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/supplychain"
	workitemwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/workitem"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	k8snodewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes"
	k8stopology "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgcloudposture "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/taint"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type canonicalGraphWriters struct {
	// cloudResourceNode / ec2InstanceNode / kubernetesWorkloadNode are wrapped
	// in the #5007 owner-ledger gate (graphowner) so a shared cross-scope node's
	// scope-derived properties resolve deterministically to the max-order-key
	// contributor. A nil-ledger gate writes through unchanged.
	cloudResourceNode *graphowner.CloudResourceGatedWriter
	ec2InstanceNode   *graphowner.EC2InstanceGatedWriter
	// cloudResourceRetracter / ec2InstanceRetracter delete predecessor-only
	// CloudResource uids under the globally-gated #6887 retract: per-uid
	// advisory lock, in-transaction global PG live-check, ledger release,
	// then the uid-anchored graph delete.
	cloudResourceRetracter          *graphowner.CloudResourceRetracter
	ec2InstanceRetracter            *graphowner.EC2InstanceRetracter
	cloudResourceEdge               *resource.CloudResourceEdgeWriter
	cloudResourceContainerImageEdge *image.CloudResourceContainerImageEdgeWriter
	appliedAsEdge                   *tfstatecypher.AppliedAsEdgeWriter
	appliedCrossStackEdge           *tfstatecypher.CrossStackEdgeWriter
	dnsRecord                       *dnscypher.Writer
	cloudflare                      *graphowner.CloudflareGraphLockedWriter
	gcpCloudResourceEdge            *gcprelationship.GCPCloudResourceEdgeWriter
	azureCloudResourceEdge          *azurerelationship.AzureCloudResourceEdgeWriter
	workloadCloudRelationshipEdge   *awsrelationship.WorkloadCloudRelationshipWriter
	kubernetesWorkloadNode          *graphowner.KubernetesWorkloadGatedWriter
	kubernetesNamespaceNode         *k8snodewriter.NamespaceNodeWriter
	kubernetesTopology              *k8stopology.GraphWriter
	securityGroupEndpointNode       *group.SecurityGroupEndpointNodeWriter
	securityGroupReachability       *group.SecurityGroupReachabilityWriter
	vpcLateralReachability          *awslateral.VPCLateralReachabilityWriter
	kubernetesCorrelationEdge       *edgewriter.KubernetesCorrelationEdgeWriter
	crossplaneSatisfiedByEdge       *sourcecypher.CrossplaneSatisfiedByEdgeWriter
	iamEscalationEdge               *iam.IAMEscalationEdgeWriter
	iamCanPerformEdge               *iam.IAMCanPerformEdgeWriter
	observabilityCoverageEdge       *edgewriter.ObservabilityCoverageEdgeWriter
	incidentRoutingEvidence         *edgewriter.IncidentRoutingEvidenceWriter
	codeTaintEvidence               *edgewriter.CodeTaintEvidenceWriter
	runtimeDeclaration              *edgewriter.RuntimeDeclarationWriter
	advisoryGroup                   *edgewriter.AdvisoryGroupWriter
	supplyChain                     *supplychainwriter.Writer
	workItemGraph                   *workitemwriter.Writer
	incidentFinding                 *incidentfindingwriter.Writer
	documentGraph                   *documentwriter.Writer
	codeInterprocEvidence           *edgewriter.CodeInterprocEvidenceWriter
	iamCanAssumeEdge                *iam.IAMCanAssumeEdgeWriter
	s3LogsToEdge                    *s3.S3LogsToEdgeWriter
	unifiedLogsTo                   *awslogs.UnifiedLogsToWriter
	s3ExternalPrincipalGrant        *s3.S3ExternalPrincipalGrantWriter
	// rdsPostureNode / ec2InternetExposureNode / ec2BlockDeviceKMSPostureNode /
	// s3InternetExposureNode are wrapped in the #5062 lock-only gate
	// (graphowner.LockOnlyGate) so their SET/REMOVE writes to shared
	// CloudResource nodes serialize against the #5007/#5066 owner-ledger gate's
	// base-property writes on the SAME uid, under the identical Postgres
	// advisory-lock key. A nil-ledger gate writes through unchanged.
	rdsPostureNode               *graphowner.RDSPostureLockedWriter
	ec2UsesProfileEdge           *ec2.EC2UsesProfileEdgeWriter
	iamInstanceProfileRoleEdge   *iam.IAMInstanceProfileRoleEdgeWriter
	ec2InternetExposureNode      *graphowner.EC2InternetExposureLockedWriter
	ec2BlockDeviceKMSPostureNode *graphowner.EC2BlockDeviceKMSPostureLockedWriter
	s3InternetExposureNode       *graphowner.S3InternetExposureLockedWriter
	// provenanceEdge projects package-ownership/publication decisions to
	// PUBLISHES edges and container-image-identity decisions to BUILT_FROM
	// edges (issue #5457). One writer instance satisfies both the
	// reducer.PackageProvenanceEdgeWriter and
	// containerimage.ContainerImageProvenanceEdgeWriter interfaces.
	provenanceEdge *edgewriter.ProvenanceEdgeWriter
	// ec2InstanceIdentityNode is wrapped in the SAME #5062 lock-only gate as
	// the four writers above (#5448): it SETs the disjoint ami_id property on
	// the same CloudResource nodes ec2InstanceNode's owner-ledger gate writes
	// to, so it must serialize against that gate on the identical
	// advisory-lock key.
	ec2InstanceIdentityNode *graphowner.EC2InstanceIdentityLockedWriter
	// ssmHostInventory writes admitted SSM host inventory observations
	// (eshu-hq/eshu#9558). It is unwrapped by owner/lock gates: observation
	// uids are content-stable and host-scoped, so no cross-scope ownership
	// or same-uid property contention applies.
	ssmHostInventory *ssm.HostNodeWriter
	// indirectExposure wraps Phase 2 indirect_exposure_* CloudResource node
	// property writes in LockOnlyGate while passing EXPOSED_VIA edge writes
	// through to the underlying Cypher writer.
	indirectExposure *graphowner.IndirectExposureLockedWriter
	// iamBroadGrant writes Phase 2 :IAMWildcardScope nodes and
	// :CAN_PERFORM_BROAD edges.
	iamBroadGrant *iambroad.WildcardScopeWriter
	// toxicCombination reads bounded host risk signals and persists Phase 3
	// :ToxicCombinationFinding nodes and :INVOLVES_RESOURCE edges (#12306).
	toxicCombination *awstoxic.ToxicCombinationWriter
	// cloudSecurityFinding upserts and retracts normalized :CloudSecurityFinding
	// nodes and verified :CloudResource :AFFECTS edges (#12405), while wrapping
	// GuardDuty detector :CloudResource mutations in LockOnlyGate (#12455).
	cloudSecurityFinding *graphowner.CloudSecurityFindingLockedWriter
	// cloudResourceOwnership upserts and retracts derived DERIVED_OWNED_BY
	// edges for ECR repositories and Lambda functions (#12462).
	cloudResourceOwnership *cloudownershipcypher.EdgeWriter
}

// newGraphOwnerGates builds the two Postgres-backed gates the canonical node
// writers share. ownerGate resolves cross-scope same-uid nodes to the
// max-(observed_at, source_fact_id) contributor through the owner ledger
// (#5007); a database without a transaction beginner yields a pass-through
// gate. lockGate serializes posture/exposure writers against ownerGate's
// same-uid base-property writes on the same advisory lock with no ledger row
// (#5062). Both carry the instruments for the locked-rows counter and
// lock-wait histogram (#5101).
func newGraphOwnerGates(database db.ExecQueryer, instruments *telemetry.Instruments) (*graphowner.Gate, *graphowner.LockOnlyGate) {
	ownerGate := graphowner.NewGate(reducerBeginner(database))
	ownerGate.Instruments = instruments
	lockGate := graphowner.NewLockOnlyGate(reducerBeginner(database))
	lockGate.Instruments = instruments
	return ownerGate, lockGate
}

// newCanonicalGraphWriters wires the canonical graph writers. reader backs
// the four posture node writers' pre-write CloudResource-existence check
// (issue #5652: a bare-MATCH-anchored UNWIND SET silently drops its write on
// the pinned production NornicDB image, so those writers now confirm a uid
// exists via a separate read before running a MERGE-anchored write) — it is
// typically the same querycontract.GraphQuery graph-read port already wired for other
// reducer read paths.
//
// searchKey is the #7245 infra search key dialect resolved from the configured
// graph backend (search.DialectForBackend): the two writers that set
// searched CloudResource fields append the key clause on Neo4j only.
func newCanonicalGraphWriters(exec sourcecypher.Executor, reader sourcecypher.PostureExistenceReader, batchSize int, ownerGate *graphowner.Gate, lockGate *graphowner.LockOnlyGate, searchKey search.Dialect) canonicalGraphWriters {
	rawCloudResourceNode, rawEC2InstanceNode := newSearchKeyedCloudNodeWriters(exec, batchSize, searchKey)
	rawKubernetesWorkloadNode := k8snodewriter.NewWorkloadNodeWriter(exec, batchSize)
	kubernetesNamespaceNode := k8snodewriter.NewNamespaceNodeWriter(exec, batchSize)
	rawRDSPostureNode := rds.NewRDSPostureNodeWriter(exec, reader, batchSize)
	rawEC2InternetExposureNode := ec2.NewEC2InternetExposureNodeWriter(exec, reader, batchSize)
	rawEC2BlockDeviceKMSPostureNode := ec2.NewEC2BlockDeviceKMSPostureNodeWriter(exec, reader, batchSize)
	rawS3InternetExposureNode := s3.NewS3InternetExposureNodeWriter(exec, reader, batchSize)
	rawEC2InstanceIdentityNode := ec2.NewEC2InstanceIdentityNodeWriter(exec, reader, batchSize)
	rawIndirectExposure := exposure.NewIndirectExposureWriter(exec, reader, batchSize)
	rawCloudflare := cloudflarecypher.NewCloudflareGraphWriter(exec, batchSize)
	return canonicalGraphWriters{
		cloudResourceNode:               graphowner.NewCloudResourceGatedWriter(ownerGate, rawCloudResourceNode.WriteCloudResourceNodes),
		ec2InstanceNode:                 graphowner.NewEC2InstanceGatedWriter(ownerGate, rawEC2InstanceNode.WriteEC2InstanceNodes),
		cloudResourceRetracter:          graphowner.NewCloudResourceRetracter(ownerGate, rawCloudResourceNode.RetractCloudResourceNodes),
		ec2InstanceRetracter:            graphowner.NewEC2InstanceRetracter(ownerGate, rawEC2InstanceNode.RetractEC2InstanceNodes),
		cloudResourceEdge:               resource.NewCloudResourceEdgeWriter(exec, batchSize),
		cloudResourceContainerImageEdge: image.NewCloudResourceContainerImageEdgeWriter(exec, batchSize),
		appliedAsEdge:                   tfstatecypher.NewAppliedAsEdgeWriter(exec, batchSize),
		appliedCrossStackEdge:           tfstatecypher.NewCrossStackEdgeWriter(exec, batchSize),
		dnsRecord:                       dnscypher.NewWriter(exec, batchSize),
		cloudflare:                      graphowner.NewCloudflareGraphLockedWriter(lockGate, rawCloudflare),
		gcpCloudResourceEdge:            gcprelationship.NewGCPCloudResourceEdgeWriter(exec, batchSize),
		azureCloudResourceEdge:          azurerelationship.NewAzureCloudResourceEdgeWriter(exec, batchSize),
		workloadCloudRelationshipEdge:   awsrelationship.NewWorkloadCloudRelationshipWriter(exec, batchSize),
		kubernetesWorkloadNode:          graphowner.NewKubernetesWorkloadGatedWriter(ownerGate, rawKubernetesWorkloadNode.WriteKubernetesWorkloadNodes),
		kubernetesNamespaceNode:         kubernetesNamespaceNode,
		kubernetesTopology:              k8stopology.NewClusterGraphWriter(exec, batchSize),
		securityGroupEndpointNode:       group.NewSecurityGroupEndpointNodeWriter(exec, batchSize),
		securityGroupReachability:       group.NewSecurityGroupReachabilityWriter(exec, batchSize),
		vpcLateralReachability:          awslateral.NewVPCLateralReachabilityWriter(exec, batchSize),
		kubernetesCorrelationEdge:       edgewriter.NewKubernetesCorrelationEdgeWriter(exec, batchSize),
		crossplaneSatisfiedByEdge:       sourcecypher.NewCrossplaneSatisfiedByEdgeWriter(exec, batchSize),
		iamEscalationEdge:               iam.NewIAMEscalationEdgeWriter(exec, batchSize),
		iamCanPerformEdge:               iam.NewIAMCanPerformEdgeWriter(exec, batchSize),
		observabilityCoverageEdge:       edgewriter.NewObservabilityCoverageEdgeWriter(exec, batchSize),
		incidentRoutingEvidence:         edgewriter.NewIncidentRoutingEvidenceWriter(exec, batchSize),
		codeTaintEvidence:               edgewriter.NewCodeTaintEvidenceWriter(exec, batchSize),
		runtimeDeclaration:              edgewriter.NewRuntimeDeclarationWriter(exec, batchSize),
		advisoryGroup:                   edgewriter.NewAdvisoryGroupWriter(exec, batchSize),
		supplyChain:                     supplychainwriter.NewEvidenceGraphWriter(exec, batchSize),
		workItemGraph:                   workitemwriter.NewWorkItemGraphWriter(exec, batchSize),
		incidentFinding:                 incidentfindingwriter.NewIncidentFindingGraphWriter(exec, batchSize),
		documentGraph:                   documentwriter.NewDocumentGraphWriter(exec, batchSize),
		codeInterprocEvidence:           edgewriter.NewCodeInterprocEvidenceWriter(exec, batchSize),
		iamCanAssumeEdge:                iam.NewIAMCanAssumeEdgeWriter(exec, batchSize),
		s3LogsToEdge:                    s3.NewS3LogsToEdgeWriter(exec, batchSize),
		unifiedLogsTo:                   awslogs.NewUnifiedLogsToWriter(exec, batchSize),
		s3ExternalPrincipalGrant:        s3.NewS3ExternalPrincipalGrantWriter(exec, batchSize),
		rdsPostureNode: graphowner.NewRDSPostureLockedWriter(
			lockGate, rawRDSPostureNode.WriteRDSPostureNodes, rawRDSPostureNode.RetractRDSPostureNodes,
		),
		ec2UsesProfileEdge:         ec2.NewEC2UsesProfileEdgeWriter(exec, batchSize),
		iamInstanceProfileRoleEdge: iam.NewIAMInstanceProfileRoleEdgeWriter(exec, batchSize),
		ec2InternetExposureNode: graphowner.NewEC2InternetExposureLockedWriter(
			lockGate, rawEC2InternetExposureNode.WriteEC2InternetExposureNodes, rawEC2InternetExposureNode.RetractEC2InternetExposureNodes,
		),
		ec2BlockDeviceKMSPostureNode: graphowner.NewEC2BlockDeviceKMSPostureLockedWriter(
			lockGate, rawEC2BlockDeviceKMSPostureNode.WriteEC2BlockDeviceKMSPostureNodes, rawEC2BlockDeviceKMSPostureNode.RetractEC2BlockDeviceKMSPostureNodes,
		),
		s3InternetExposureNode: graphowner.NewS3InternetExposureLockedWriter(
			lockGate, rawS3InternetExposureNode.WriteS3InternetExposureNodes, rawS3InternetExposureNode.RetractS3InternetExposureNodes,
		),
		provenanceEdge: edgewriter.NewProvenanceEdgeWriter(exec, batchSize),
		ec2InstanceIdentityNode: graphowner.NewEC2InstanceIdentityLockedWriter(
			lockGate, rawEC2InstanceIdentityNode.WriteEC2InstanceIdentityNodes, rawEC2InstanceIdentityNode.RetractEC2InstanceIdentityNodes,
		),
		ssmHostInventory: ssm.NewHostNodeWriter(exec, reader, batchSize),
		indirectExposure: graphowner.NewIndirectExposureLockedWriter(
			lockGate,
			rawIndirectExposure.WriteIndirectExposureEdges,
			rawIndirectExposure.RetractIndirectExposureEdges,
			rawIndirectExposure.RetractScopeIndirectExposureEdges,
			rawIndirectExposure.WriteIndirectExposureNodes,
			rawIndirectExposure.RetractIndirectExposureNodes,
			rawIndirectExposure.RetractScopeIndirectExposureNodes,
		),
		iamBroadGrant:          iambroad.NewWildcardScopeWriter(exec, batchSize),
		toxicCombination:       awstoxic.NewToxicCombinationWriter(exec, reader, batchSize),
		cloudSecurityFinding:   graphowner.NewCloudSecurityFindingLockedWriter(lockGate, cypherfinding.NewGraphWriter(exec, reader, batchSize)),
		cloudResourceOwnership: cloudownershipcypher.NewDerivedOwnershipEdgeWriter(exec, reader, batchSize),
	}
}

// seedReducerProjectedSourceLedgers runs buildReducerService's three one-time,
// idempotent startup backfills that seed the projected-edge/-node ledgers from
// existing graph state, so each ledger is a superset of the graph at deploy
// time. Extracted out of buildReducerService (go/cmd/reducer/main.go) to keep
// that file under the repo's file-size budget; it is grouped here alongside
// the canonical graph writer construction it feeds (the AWS/Azure/GCP
// relationship, observability-coverage, and security-group-reachability
// materialization handlers wired from canonicalGraphWriters all read this
// backfill's ProjectedSourceLedger before their first post-deploy retract).
//
//   - The TAINT_FLOWS_TO interproc-edge ledger and the CodeTaintEvidence
//     node ledger share one StateMarker and must run in that order (mirrors
//     the interproc edge backfill).
//   - The projected-source-edge ledger (AWS/Azure/GCP relationship,
//     observability-coverage, and security-group-reachability evidence) is
//     returned so the caller can reuse the SAME store instance as
//     reducer.DefaultHandlers.ProjectedSourceLedger — one store serves both
//     this backfill and the runtime handlers.
//
// Each backfiller runs against context.Background(), not a caller-supplied
// context, matching this startup sequence's pre-existing behavior: it must
// complete before the reducer service begins serving work, independent of any
// request-scoped deadline the caller may be operating under.
func seedReducerProjectedSourceLedgers(database db.ExecQueryer, graphReader querycontract.GraphQuery) (postgres.ProjectedSourceEdgeStore, error) {
	backfillStateMarker := postgres.NewCodeValueFlowBackfillStateStore(database)
	backfiller := taint.InterprocProjectedEdgeBackfiller{
		Reader:      taint.InterprocProjectedEdgeBackfillReader{Graph: graphReader},
		Ledger:      taintstore.NewCodeInterprocProjectedEdgeStore(database),
		StateMarker: backfillStateMarker,
		EvidenceSources: []string{
			taint.InterprocEvidenceSource(),
			taint.InterprocFixpointEvidenceSource(),
		},
	}
	if err := backfiller.Run(context.Background()); err != nil {
		return postgres.ProjectedSourceEdgeStore{}, fmt.Errorf("code interproc projected edge backfill: %w", err)
	}
	taintNodeBackfiller := taint.ProjectedNodeBackfiller{
		Reader:      taint.ProjectedNodeBackfillReader{Graph: graphReader},
		Ledger:      taintstore.NewCodeTaintEvidenceProjectedNodeStore(database),
		StateMarker: backfillStateMarker,
		EvidenceSources: []string{
			taint.EvidenceSource(),
		},
	}
	if err := taintNodeBackfiller.Run(context.Background()); err != nil {
		return postgres.ProjectedSourceEdgeStore{}, fmt.Errorf("code taint evidence projected node backfill: %w", err)
	}
	projectedSourceEdgeStore := postgres.NewProjectedSourceEdgeStore(database)
	projectedSourceEdgeBackfiller := reducer.ProjectedSourceEdgeBackfiller{
		Reader:      reducer.ProjectedSourceEdgeBackfillReader{Graph: graphReader},
		Ledger:      projectedSourceEdgeStore,
		StateMarker: backfillStateMarker,
		EvidenceSources: []string{
			reducer.AWSRelationshipEvidenceSource(),
			reducer.AzureRelationshipEvidenceSource(),
			reducer.GCPRelationshipEvidenceSource(),
			obscoverage.ObservabilityCoverageEvidenceSource(),
			secgroup.SecurityGroupReachabilityEvidenceSource(),
		},
	}
	if err := projectedSourceEdgeBackfiller.Run(context.Background()); err != nil {
		return postgres.ProjectedSourceEdgeStore{}, fmt.Errorf("projected source edge backfill: %w", err)
	}
	return projectedSourceEdgeStore, nil
}

// newSearchKeyedCloudNodeWriters builds the two reducer writers that set
// searched CloudResource fields, with the #7245 infra search key dialect.
func newSearchKeyedCloudNodeWriters(
	exec sourcecypher.Executor,
	batchSize int,
	searchKey search.Dialect,
) (*resource.CloudResourceNodeWriter, *ec2.EC2InstanceNodeWriter) {
	return resource.NewCloudResourceNodeWriterWithDialect(exec, batchSize, searchKey),
		ec2.NewEC2InstanceNodeWriterWithDialect(exec, batchSize, searchKey)
}

func securityFindingResourceLookup(graphReader querycontract.GraphQuery) cloudsecurityfinding.ResourceLookup {
	if graphReader == nil {
		return nil
	}
	return cloudsecurityfinding.GraphResourceLookup{Graph: graphReader}
}

// cloudPostureExposureProjector wires the #12549 projection of canonical graph
// exposure into cloud_vulnerability_posture_current. Without a graph reader
// there is no canonical exposure to read, and without a transaction-capable
// database no cloudposture store can write (ReconcileExposure, like
// ReplaceScopeGeneration, fails with ErrTransactionRequired), so the
// projection stays disabled in both cases. The production postgres.SQLDB opens
// transactions.
func cloudPostureExposureProjector(graphReader querycontract.GraphQuery, database db.ExecQueryer) internetexposure.PostureExposureProjector {
	if graphReader == nil || database == nil {
		return nil
	}
	if _, ok := database.(db.Beginner); !ok {
		return nil
	}
	return internetexposure.GraphPostureExposureProjector{
		Graph: graphReader,
		Store: pgcloudposture.NewPostureStore(database),
	}
}

// loadReducerGraphBackend loads the configured graph backend and the #7245
// infra search key dialect it implies (search.DialectForBackend), so
// buildReducerService resolves both where it already loads the backend.
func loadReducerGraphBackend(getenv func(string) string) (runtimecfg.GraphBackend, search.Dialect, error) {
	backend, err := runtimecfg.LoadGraphBackend(getenv)
	if err != nil {
		return "", 0, err
	}
	searchKey, err := search.DialectForBackend(graph.SchemaBackend(backend))
	if err != nil {
		return "", 0, err
	}
	return backend, searchKey, nil
}

// newReducerCanonicalGraphWriters builds the #5007/#5062 owner-ledger and
// lock-only gates for the canonical node writers, then the writers, with the
// #7245 infra search key dialect.
func newReducerCanonicalGraphWriters(
	exec sourcecypher.Executor,
	reader sourcecypher.PostureExistenceReader,
	batchSize int,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	searchKey search.Dialect,
) canonicalGraphWriters {
	ownerGate, lockGate := newGraphOwnerGates(database, instruments)
	return newCanonicalGraphWriters(exec, reader, batchSize, ownerGate, lockGate, searchKey)
}

type toxicCombinationReducerAdapter struct {
	writer *awstoxic.ToxicCombinationWriter
}

func (a toxicCombinationReducerAdapter) ReadHostRiskSignals(ctx context.Context, hostUIDs []string) ([]toxiccombo.HostRiskInput, error) {
	signals, err := a.writer.ReadHostRiskSignals(ctx, hostUIDs)
	if err != nil {
		return nil, err
	}
	out := make([]toxiccombo.HostRiskInput, 0, len(signals))
	for _, s := range signals {
		out = append(out, convertToxicSignals(s))
	}
	return out, nil
}

func (a toxicCombinationReducerAdapter) WriteToxicCombinationFindings(
	ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string,
) error {
	return a.writer.WriteToxicCombinationFindings(ctx, rows, scopeID, generationID, evidenceSource)
}

func (a toxicCombinationReducerAdapter) RetractToxicCombinationFindings(
	ctx context.Context, scopeIDs []string, generationID, evidenceSource string,
) error {
	return a.writer.RetractToxicCombinationFindings(ctx, scopeIDs, generationID, evidenceSource)
}

func (a toxicCombinationReducerAdapter) RetractScopeToxicCombinationFindings(
	ctx context.Context, scopeIDs []string, evidenceSource string,
) error {
	return a.writer.RetractScopeToxicCombinationFindings(ctx, scopeIDs, evidenceSource)
}

func convertToxicSignals(s awstoxic.HostGraphSignals) toxiccombo.HostRiskInput {
	in := toxiccombo.HostRiskInput{
		UID: s.UID, ARN: s.ARN, ResourceID: s.ResourceID, Name: s.Name,
		AccountID: s.AccountID, Region: s.Region, Environment: s.Environment,
		IMDSv2Required: s.IMDSv2Required, IMDSHTTPEndpoint: s.IMDSHTTPEndpoint,
		IMDSHTTPPutHopLimit: s.IMDSHTTPPutHopLimit, PublicIPAssociated: s.PublicIPAssociated,
		IndirectlyExposed: s.IndirectlyExposed, IndirectWAFPosture: s.IndirectWAFPosture,
		IndirectOriginBypassRisk: s.IndirectOriginBypassRisk, IndirectEntryPointUID: s.IndirectEntryPointUID,
		InstanceProfileARN: s.InstanceProfileARN, LateralReachCount: s.LateralReachCount,
		LateralPeerUIDs: s.LateralPeerUIDs, LateralEvidenceIDs: s.LateralEvidenceIDs,
	}
	for _, e := range s.ExposureEdges {
		in.ExposureEdges = append(in.ExposureEdges, toxiccombo.ExposureEdge{
			EntryPointUID: e.EntryPointUID, EntryPointName: e.EntryPointName,
			ExposureMode: e.ExposureMode, WAFPosture: e.WAFPosture,
			OriginBypassRisk: e.OriginBypassRisk, SourceFactIDs: e.SourceFactIDs,
		})
	}
	for _, g := range s.BroadIAMGrants {
		in.BroadIAMGrants = append(in.BroadIAMGrants, toxiccombo.BroadIAMGrant{
			RoleUID: g.RoleUID, RoleARN: g.RoleARN, RoleName: g.RoleName,
			ScopeUID: g.ScopeUID, ScopeKind: g.ScopeKind, Service: g.Service,
			WildcardTier: g.WildcardTier, Actions: g.Actions,
			Conditioned: g.Conditioned, SourceFactIDs: g.SourceFactIDs,
		})
	}
	for _, r := range s.UnrestrictedEgress {
		in.UnrestrictedEgress = append(in.UnrestrictedEgress, toxiccombo.EgressRule{
			SGUID: r.SGUID, SGName: r.SGName, RuleUID: r.RuleUID,
			IPProtocol: r.IPProtocol, FromPort: r.FromPort, ToPort: r.ToPort,
			CIDR: r.CIDR, SourceFactID: r.SourceFactID,
		})
	}
	convertToxicInventorySignals(s, &in)
	return in
}

func convertToxicInventorySignals(s awstoxic.HostGraphSignals, in *toxiccombo.HostRiskInput) {
	for _, p := range s.SSMApplications {
		in.SSMApplications = append(in.SSMApplications, toxiccombo.SSMPackage{
			Name: p.Name, Version: p.Version, Release: p.Release,
			Architecture: p.Architecture, SourceFactID: p.SourceFactID,
		})
	}
	if s.SSMPlatform != nil {
		in.SSMPlatform = &toxiccombo.SSMPlatform{
			PlatformType: s.SSMPlatform.PlatformType, PlatformName: s.SSMPlatform.PlatformName,
			PlatformVersion: s.SSMPlatform.PlatformVersion, SourceFactID: s.SSMPlatform.SourceFactID,
		}
	}
	for _, rl := range s.RepoLinks {
		in.RepoLinks = append(in.RepoLinks, toxiccombo.RepoLink{
			RepoID: rl.RepoID, RepoName: rl.RepoName, LinkSource: rl.LinkSource,
		})
	}
	for _, ag := range s.AdvisoryGroups {
		in.AdvisoryGroups = append(in.AdvisoryGroups, toxiccombo.AdvisoryGroup{
			RepoID: ag.RepoID, AdvisoryGroupID: ag.AdvisoryGroupID, CVEIDs: ag.CVEIDs,
			AdvisoryIDs: ag.AdvisoryIDs, Ecosystem: ag.Ecosystem, PURL: ag.PURL,
		})
	}
	for _, rd := range s.RuntimeDeclarations {
		in.RuntimeDeclarations = append(in.RuntimeDeclarations, toxiccombo.RuntimeDecl{
			RepoID: rd.RepoID, Runtime: rd.Runtime, RawSpec: rd.RawSpec, SpecKind: rd.SpecKind,
			VersionMajor: rd.VersionMajor, VersionMinor: rd.VersionMinor, Distribution: rd.Distribution,
		})
	}
}
