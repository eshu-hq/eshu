// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/graph"
	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	internetexposure "github.com/eshu-hq/eshu/go/internal/reducer/aws/exposure"
	secgroup "github.com/eshu-hq/eshu/go/internal/reducer/aws/security/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/taint"
	"github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage"
	cloudsecurityfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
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
	cyphercyphercrossplane "github.com/eshu-hq/eshu/go/internal/storage/cypher/crossplane"
	cypheradvisorywriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/advisory"
	cyphercodeevidencewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/code/evidence"
	documentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
	cypherincidentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incident"
	incidentfindingwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incidentfinding"
	cypherk8scorrwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/kubernetes/correlation"
	cypherobswriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/observability"
	cypherprovenancewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/provenance"
	cypherruntimedeclwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/runtime/declaration"
	supplychainwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/supplychain"
	workitemwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/workitem"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	k8snodewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes"
	k8stopology "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
	pgcloudposture "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/taint"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// CanonicalWriters bundles the canonical graph writers constructed at reducer startup.
type CanonicalWriters struct {
	// CloudResourceNode / EC2InstanceNode / KubernetesWorkloadNode are wrapped
	// in the #5007 owner-ledger gate (graphowner) so a shared cross-scope node's
	// scope-derived properties resolve deterministically to the max-order-key
	// contributor. A nil-ledger gate writes through unchanged.
	CloudResourceNode *graphowner.CloudResourceGatedWriter
	EC2InstanceNode   *graphowner.EC2InstanceGatedWriter
	// CloudResourceRetracter / EC2InstanceRetracter delete predecessor-only
	// CloudResource uids under the globally-gated #6887 retract: per-uid
	// advisory lock, in-transaction global PG live-check, ledger release,
	// then the uid-anchored graph delete.
	CloudResourceRetracter          *graphowner.CloudResourceRetracter
	EC2InstanceRetracter            *graphowner.EC2InstanceRetracter
	CloudResourceEdge               *resource.CloudResourceEdgeWriter
	CloudResourceContainerImageEdge *image.CloudResourceContainerImageEdgeWriter
	AppliedAsEdge                   *tfstatecypher.AppliedAsEdgeWriter
	AppliedCrossStackEdge           *tfstatecypher.CrossStackEdgeWriter
	DNSRecord                       *dnscypher.Writer
	Cloudflare                      *graphowner.CloudflareGraphLockedWriter
	GCPCloudResourceEdge            *gcprelationship.GCPCloudResourceEdgeWriter
	AzureCloudResourceEdge          *azurerelationship.AzureCloudResourceEdgeWriter
	WorkloadCloudRelationshipEdge   *awsrelationship.WorkloadCloudRelationshipWriter
	KubernetesWorkloadNode          *graphowner.KubernetesWorkloadGatedWriter
	KubernetesNamespaceNode         *k8snodewriter.NamespaceNodeWriter
	KubernetesTopology              *k8stopology.GraphWriter
	SecurityGroupEndpointNode       *group.SecurityGroupEndpointNodeWriter
	SecurityGroupReachability       *group.SecurityGroupReachabilityWriter
	VPCLateralReachability          *awslateral.VPCLateralReachabilityWriter
	KubernetesCorrelationEdge       *cypherk8scorrwriter.KubernetesCorrelationEdgeWriter
	CrossplaneSatisfiedByEdge       *cyphercyphercrossplane.CrossplaneSatisfiedByEdgeWriter
	IAMEscalationEdge               *iam.IAMEscalationEdgeWriter
	IAMCanPerformEdge               *iam.IAMCanPerformEdgeWriter
	ObservabilityCoverageEdge       *cypherobswriter.ObservabilityCoverageEdgeWriter
	IncidentRoutingEvidence         *cypherincidentwriter.IncidentRoutingEvidenceWriter
	CodeTaintEvidence               *cyphercodeevidencewriter.CodeTaintEvidenceWriter
	RuntimeDeclaration              *cypherruntimedeclwriter.RuntimeDeclarationWriter
	AdvisoryGroup                   *cypheradvisorywriter.AdvisoryGroupWriter
	SupplyChain                     *supplychainwriter.Writer
	WorkItemGraph                   *workitemwriter.Writer
	IncidentFinding                 *incidentfindingwriter.Writer
	DocumentGraph                   *documentwriter.Writer
	CodeInterprocEvidence           *cyphercodeevidencewriter.CodeInterprocEvidenceWriter
	IAMCanAssumeEdge                *iam.IAMCanAssumeEdgeWriter
	S3LogsToEdge                    *s3.S3LogsToEdgeWriter
	// GenericNode, GenericEdge, and GenericNodeProperty are the schema-driven
	// writers declarative rule packs apply admitted intents through
	// (rulepack.Handler). Node and property writers use the backend search
	// dialect, as the generic package contract requires.
	GenericNode              *generic.GenericNodeWriter
	GenericEdge              *generic.GenericEdgeWriter
	GenericNodeProperty      *generic.GenericNodePropertyWriter
	UnifiedLogsTo            *awslogs.UnifiedLogsToWriter
	S3ExternalPrincipalGrant *s3.S3ExternalPrincipalGrantWriter
	// RDSPostureNode / EC2InternetExposureNode / EC2BlockDeviceKMSPostureNode /
	// S3InternetExposureNode are wrapped in the #5062 lock-only gate
	// (graphowner.LockOnlyGate) so their SET/REMOVE writes to shared
	// CloudResource nodes serialize against the #5007/#5066 owner-ledger gate's
	// base-property writes on the SAME uid, under the identical Postgres
	// advisory-lock key. A nil-ledger gate writes through unchanged.
	RDSPostureNode               *graphowner.RDSPostureLockedWriter
	EC2UsesProfileEdge           *ec2.EC2UsesProfileEdgeWriter
	IAMInstanceProfileRoleEdge   *iam.IAMInstanceProfileRoleEdgeWriter
	EC2InternetExposureNode      *graphowner.EC2InternetExposureLockedWriter
	EC2BlockDeviceKMSPostureNode *graphowner.EC2BlockDeviceKMSPostureLockedWriter
	S3InternetExposureNode       *graphowner.S3InternetExposureLockedWriter
	// ProvenanceEdge projects package-ownership/publication decisions to
	// PUBLISHES edges and container-image-identity decisions to BUILT_FROM
	// edges (issue #5457). One writer instance satisfies both the
	// reducer.PackageProvenanceEdgeWriter and
	// containerimage.ContainerImageProvenanceEdgeWriter interfaces.
	ProvenanceEdge *cypherprovenancewriter.ProvenanceEdgeWriter
	// EC2InstanceIdentityNode is wrapped in the SAME #5062 lock-only gate as
	// the four writers above (#5448): it SETs the disjoint ami_id property on
	// the same CloudResource nodes EC2InstanceNode's owner-ledger gate writes
	// to, so it must serialize against that gate on the identical
	// advisory-lock key.
	EC2InstanceIdentityNode *graphowner.EC2InstanceIdentityLockedWriter
	// SSMHostInventory writes admitted SSM host inventory observations
	// (eshu-hq/eshu#9558). It is unwrapped by owner/lock gates: observation
	// uids are content-stable and host-scoped, so no cross-scope ownership
	// or same-uid property contention applies.
	SSMHostInventory *ssm.HostNodeWriter
	// IndirectExposure wraps Phase 2 indirect_exposure_* CloudResource node
	// property writes in LockOnlyGate while passing EXPOSED_VIA edge writes
	// through to the underlying Cypher writer.
	IndirectExposure *graphowner.IndirectExposureLockedWriter
	// IAMBroadGrant writes Phase 2 :IAMWildcardScope nodes and
	// :CAN_PERFORM_BROAD edges.
	IAMBroadGrant *iambroad.WildcardScopeWriter
	// ToxicCombination reads bounded host risk signals and persists Phase 3
	// :ToxicCombinationFinding nodes and :INVOLVES_RESOURCE edges (#12306).
	ToxicCombination *awstoxic.ToxicCombinationWriter
	// CloudSecurityFinding upserts and retracts normalized :CloudSecurityFinding
	// nodes and verified :CloudResource :AFFECTS edges (#12405), while wrapping
	// GuardDuty detector :CloudResource mutations in LockOnlyGate (#12455).
	CloudSecurityFinding *graphowner.CloudSecurityFindingLockedWriter
	// CloudResourceOwnership upserts and retracts derived DERIVED_OWNED_BY
	// edges for ECR repositories and Lambda functions (#12462).
	CloudResourceOwnership *cloudownershipcypher.EdgeWriter
}

// NewOwnerGates builds the two Postgres-backed gates the canonical node
// writers share. ownerGate resolves cross-scope same-uid nodes to the
// max-(observed_at, source_fact_id) contributor through the owner ledger
// (#5007); a database without a transaction beginner yields a pass-through
// gate. lockGate serializes posture/exposure writers against ownerGate's
// same-uid base-property writes on the same advisory lock with no ledger row
// (#5062). Both carry the instruments for the locked-rows counter and
// lock-wait histogram (#5101).
func NewOwnerGates(database db.ExecQueryer, instruments *telemetry.Instruments) (*graphowner.Gate, *graphowner.LockOnlyGate) {
	beginner, _ := database.(db.Beginner)
	ownerGate := graphowner.NewGate(beginner)
	ownerGate.Instruments = instruments
	lockGate := graphowner.NewLockOnlyGate(beginner)
	lockGate.Instruments = instruments
	return ownerGate, lockGate
}

// NewCanonicalWritersWithGates wires the canonical graph writers. reader backs
// the four posture node writers' pre-write CloudResource-existence check
// (issue #5652: a bare-MATCH-anchored UNWIND SET silently drops its write on
// the pinned production NornicDB image, so those writers now confirm a uid
// exists via a separate read before running a MERGE-anchored write) — it is
// typically the same readport.GraphQuery graph-read port already wired for other
// reducer read paths.
//
// searchKey is the #7245 infra search key dialect resolved from the configured
// graph backend (search.DialectForBackend): the two writers that set
// searched CloudResource fields append the key clause on Neo4j only.
func NewCanonicalWritersWithGates(exec sourcecypher.Executor, reader sourcecypher.PostureExistenceReader, batchSize int, ownerGate *graphowner.Gate, lockGate *graphowner.LockOnlyGate, searchKey search.Dialect) CanonicalWriters {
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
	return CanonicalWriters{
		CloudResourceNode:               graphowner.NewCloudResourceGatedWriter(ownerGate, rawCloudResourceNode.WriteCloudResourceNodes),
		EC2InstanceNode:                 graphowner.NewEC2InstanceGatedWriter(ownerGate, rawEC2InstanceNode.WriteEC2InstanceNodes),
		CloudResourceRetracter:          graphowner.NewCloudResourceRetracter(ownerGate, rawCloudResourceNode.RetractCloudResourceNodes),
		EC2InstanceRetracter:            graphowner.NewEC2InstanceRetracter(ownerGate, rawEC2InstanceNode.RetractEC2InstanceNodes),
		CloudResourceEdge:               resource.NewCloudResourceEdgeWriter(exec, batchSize),
		CloudResourceContainerImageEdge: image.NewCloudResourceContainerImageEdgeWriter(exec, batchSize),
		AppliedAsEdge:                   tfstatecypher.NewAppliedAsEdgeWriter(exec, batchSize),
		AppliedCrossStackEdge:           tfstatecypher.NewCrossStackEdgeWriter(exec, batchSize),
		DNSRecord:                       dnscypher.NewWriter(exec, batchSize),
		Cloudflare:                      graphowner.NewCloudflareGraphLockedWriter(lockGate, rawCloudflare),
		GCPCloudResourceEdge:            gcprelationship.NewGCPCloudResourceEdgeWriter(exec, batchSize),
		AzureCloudResourceEdge:          azurerelationship.NewAzureCloudResourceEdgeWriter(exec, batchSize),
		WorkloadCloudRelationshipEdge:   awsrelationship.NewWorkloadCloudRelationshipWriter(exec, batchSize),
		KubernetesWorkloadNode:          graphowner.NewKubernetesWorkloadGatedWriter(ownerGate, rawKubernetesWorkloadNode.WriteKubernetesWorkloadNodes, rawKubernetesWorkloadNode.RetractStaleKubernetesWorkloadNodes),
		KubernetesNamespaceNode:         kubernetesNamespaceNode,
		KubernetesTopology:              k8stopology.NewClusterGraphWriter(exec, batchSize),
		SecurityGroupEndpointNode:       group.NewSecurityGroupEndpointNodeWriter(exec, batchSize),
		SecurityGroupReachability:       group.NewSecurityGroupReachabilityWriter(exec, batchSize),
		VPCLateralReachability:          awslateral.NewVPCLateralReachabilityWriter(exec, batchSize),
		KubernetesCorrelationEdge:       cypherk8scorrwriter.NewKubernetesCorrelationEdgeWriter(exec, batchSize),
		CrossplaneSatisfiedByEdge:       cyphercyphercrossplane.NewCrossplaneSatisfiedByEdgeWriter(exec, batchSize),
		IAMEscalationEdge:               iam.NewIAMEscalationEdgeWriter(exec, batchSize),
		IAMCanPerformEdge:               iam.NewIAMCanPerformEdgeWriter(exec, batchSize),
		ObservabilityCoverageEdge:       cypherobswriter.NewObservabilityCoverageEdgeWriter(exec, batchSize),
		IncidentRoutingEvidence:         cypherincidentwriter.NewIncidentRoutingEvidenceWriter(exec, batchSize),
		CodeTaintEvidence:               cyphercodeevidencewriter.NewCodeTaintEvidenceWriter(exec, batchSize),
		RuntimeDeclaration:              cypherruntimedeclwriter.NewRuntimeDeclarationWriter(exec, batchSize),
		AdvisoryGroup:                   cypheradvisorywriter.NewAdvisoryGroupWriter(exec, batchSize),
		SupplyChain:                     supplychainwriter.NewEvidenceGraphWriter(exec, batchSize),
		WorkItemGraph:                   workitemwriter.NewWorkItemGraphWriter(exec, batchSize),
		IncidentFinding:                 incidentfindingwriter.NewIncidentFindingGraphWriter(exec, batchSize),
		DocumentGraph:                   documentwriter.NewDocumentGraphWriter(exec, batchSize),
		CodeInterprocEvidence:           cyphercodeevidencewriter.NewCodeInterprocEvidenceWriter(exec, batchSize),
		IAMCanAssumeEdge:                iam.NewIAMCanAssumeEdgeWriter(exec, batchSize),
		GenericNode:                     generic.NewGenericNodeWriterWithDialect(exec, batchSize, searchKey),
		GenericEdge:                     generic.NewGenericEdgeWriter(exec, batchSize),
		GenericNodeProperty:             generic.NewGenericNodePropertyWriterWithDialect(exec, batchSize, searchKey),
		S3LogsToEdge:                    s3.NewS3LogsToEdgeWriter(exec, batchSize),
		UnifiedLogsTo:                   awslogs.NewUnifiedLogsToWriter(exec, batchSize),
		S3ExternalPrincipalGrant:        s3.NewS3ExternalPrincipalGrantWriter(exec, batchSize),
		RDSPostureNode: graphowner.NewRDSPostureLockedWriter(
			lockGate, rawRDSPostureNode.WriteRDSPostureNodes, rawRDSPostureNode.RetractRDSPostureNodes,
		),
		EC2UsesProfileEdge:         ec2.NewEC2UsesProfileEdgeWriter(exec, batchSize),
		IAMInstanceProfileRoleEdge: iam.NewIAMInstanceProfileRoleEdgeWriter(exec, batchSize),
		EC2InternetExposureNode: graphowner.NewEC2InternetExposureLockedWriter(
			lockGate, rawEC2InternetExposureNode.WriteEC2InternetExposureNodes, rawEC2InternetExposureNode.RetractEC2InternetExposureNodes,
		),
		EC2BlockDeviceKMSPostureNode: graphowner.NewEC2BlockDeviceKMSPostureLockedWriter(
			lockGate, rawEC2BlockDeviceKMSPostureNode.WriteEC2BlockDeviceKMSPostureNodes, rawEC2BlockDeviceKMSPostureNode.RetractEC2BlockDeviceKMSPostureNodes,
		),
		S3InternetExposureNode: graphowner.NewS3InternetExposureLockedWriter(
			lockGate, rawS3InternetExposureNode.WriteS3InternetExposureNodes, rawS3InternetExposureNode.RetractS3InternetExposureNodes,
		),
		ProvenanceEdge: cypherprovenancewriter.NewProvenanceEdgeWriter(exec, batchSize),
		EC2InstanceIdentityNode: graphowner.NewEC2InstanceIdentityLockedWriter(
			lockGate, rawEC2InstanceIdentityNode.WriteEC2InstanceIdentityNodes, rawEC2InstanceIdentityNode.RetractEC2InstanceIdentityNodes,
		),
		SSMHostInventory: ssm.NewHostNodeWriter(exec, reader, batchSize),
		IndirectExposure: graphowner.NewIndirectExposureLockedWriter(
			lockGate,
			rawIndirectExposure.WriteIndirectExposureEdges,
			rawIndirectExposure.RetractIndirectExposureEdges,
			rawIndirectExposure.RetractScopeIndirectExposureEdges,
			rawIndirectExposure.WriteIndirectExposureNodes,
			rawIndirectExposure.RetractIndirectExposureNodes,
			rawIndirectExposure.RetractScopeIndirectExposureNodes,
		),
		IAMBroadGrant:          iambroad.NewWildcardScopeWriter(exec, batchSize),
		ToxicCombination:       awstoxic.NewToxicCombinationWriter(exec, reader, batchSize),
		CloudSecurityFinding:   graphowner.NewCloudSecurityFindingLockedWriter(lockGate, cypherfinding.NewGraphWriter(exec, reader, batchSize)),
		CloudResourceOwnership: cloudownershipcypher.NewDerivedOwnershipEdgeWriter(exec, reader, batchSize),
	}
}

// SeedProjectedSourceLedgers runs buildReducerService's three one-time,
// idempotent startup backfills that seed the projected-edge/-node ledgers from
// existing graph state, so each ledger is a superset of the graph at deploy
// time.
func SeedProjectedSourceLedgers(ctx context.Context, database db.ExecQueryer, graphReader readport.GraphQuery) (valueflow.ProjectedSourceEdgeStore, error) {
	backfillStateMarker := valueflow.NewCodeValueFlowBackfillStateStore(database)
	backfiller := taint.InterprocProjectedEdgeBackfiller{
		Reader:      taint.InterprocProjectedEdgeBackfillReader{Graph: graphReader},
		Ledger:      taintstore.NewCodeInterprocProjectedEdgeStore(database),
		StateMarker: backfillStateMarker,
		EvidenceSources: []string{
			taint.InterprocEvidenceSource(),
			taint.InterprocFixpointEvidenceSource(),
		},
	}
	if err := backfiller.Run(ctx); err != nil {
		return valueflow.ProjectedSourceEdgeStore{}, fmt.Errorf("code interproc projected edge backfill: %w", err)
	}
	taintNodeBackfiller := taint.ProjectedNodeBackfiller{
		Reader:      taint.ProjectedNodeBackfillReader{Graph: graphReader},
		Ledger:      taintstore.NewCodeTaintEvidenceProjectedNodeStore(database),
		StateMarker: backfillStateMarker,
		EvidenceSources: []string{
			taint.EvidenceSource(),
		},
	}
	if err := taintNodeBackfiller.Run(ctx); err != nil {
		return valueflow.ProjectedSourceEdgeStore{}, fmt.Errorf("code taint evidence projected node backfill: %w", err)
	}
	projectedSourceEdgeStore := valueflow.NewProjectedSourceEdgeStore(database)
	projectedSourceEdgeBackfiller := cloud.ProjectedSourceEdgeBackfiller{
		Reader:      cloud.ProjectedSourceEdgeBackfillReader{Graph: graphReader},
		Ledger:      projectedSourceEdgeStore,
		StateMarker: backfillStateMarker,
		EvidenceSources: []string{
			cloud.AWSRelationshipEvidenceSource(),
			cloud.AzureRelationshipEvidenceSource(),
			cloud.GCPRelationshipEvidenceSource(),
			coverage.ObservabilityCoverageEvidenceSource(),
			secgroup.SecurityGroupReachabilityEvidenceSource(),
		},
	}
	if err := projectedSourceEdgeBackfiller.Run(ctx); err != nil {
		return valueflow.ProjectedSourceEdgeStore{}, fmt.Errorf("projected source edge backfill: %w", err)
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

// SecurityFindingResourceLookup adapts graphReader to the cloud security finding
// resource lookup port, returning nil when no graph reader is wired.
func SecurityFindingResourceLookup(graphReader readport.GraphQuery) cloudsecurityfinding.ResourceLookup {
	if graphReader == nil {
		return nil
	}
	return cloudsecurityfinding.GraphResourceLookup{Graph: graphReader}
}

// CloudPostureExposureProjector wires the #12549 projection of canonical graph
// exposure into cloud_vulnerability_posture_current. Without a graph reader
// there is no canonical exposure to read, and without a transaction-capable
// database no cloudposture store can write (ReconcileExposure, like
// ReplaceScopeGeneration, fails with ErrTransactionRequired), so the
// projection stays disabled in both cases. The production postgres.SQLDB opens
// transactions.
func CloudPostureExposureProjector(graphReader readport.GraphQuery, database db.ExecQueryer) internetexposure.PostureExposureProjector {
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

// LoadBackend loads the configured graph backend and the #7245
// infra search key dialect it implies (search.DialectForBackend).
func LoadBackend(getenv func(string) string) (runtimecfg.GraphBackend, search.Dialect, error) {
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

// NewCanonicalWriters builds the #5007/#5062 owner-ledger and
// lock-only gates for the canonical node writers, then the writers, with the
// #7245 infra search key dialect.
func NewCanonicalWriters(
	exec sourcecypher.Executor,
	reader sourcecypher.PostureExistenceReader,
	batchSize int,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	searchKey search.Dialect,
) CanonicalWriters {
	ownerGate, lockGate := NewOwnerGates(database, instruments)
	return NewCanonicalWritersWithGates(exec, reader, batchSize, ownerGate, lockGate, searchKey)
}
