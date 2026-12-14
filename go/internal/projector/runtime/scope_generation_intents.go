// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/access/posture"
	"github.com/eshu-hq/eshu/go/internal/projector/cicd/run/correlation"
	"github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/ec2"
	iamescalation "github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/iam/escalation"
	iamprofile "github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/iam/instance/profile"
	iamperform "github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/iam/perform"
	iamtrust "github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/iam/trust"
	awsimage "github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/image"
	awsownership "github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/ownership"
	"github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/rds"
	"github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/relationship"
	"github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/resource"
	awsdrift "github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/runtime/drift"
	"github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/s3"
	projectorssm "github.com/eshu-hq/eshu/go/internal/projector/cloud/aws/ssm"
	projectorazure "github.com/eshu-hq/eshu/go/internal/projector/cloud/azure"
	projectordns "github.com/eshu-hq/eshu/go/internal/projector/cloud/dns"
	projectorgcp "github.com/eshu-hq/eshu/go/internal/projector/cloud/gcp"
	inventory "github.com/eshu-hq/eshu/go/internal/projector/cloud/inventory"
	multidrift "github.com/eshu-hq/eshu/go/internal/projector/cloud/runtime/drift/multi"
	projectortfstate "github.com/eshu-hq/eshu/go/internal/projector/cloud/tfstate"
	projectorcloudflare "github.com/eshu-hq/eshu/go/internal/projector/cloudflare"
	summary "github.com/eshu-hq/eshu/go/internal/projector/code/function/summary"
	interproc "github.com/eshu-hq/eshu/go/internal/projector/code/interproc/evidence"
	taint "github.com/eshu-hq/eshu/go/internal/projector/code/taint/evidence"
	containerimageidentity "github.com/eshu-hq/eshu/go/internal/projector/container/image/identity"
	projectorcrossplanesatisfaction "github.com/eshu-hq/eshu/go/internal/projector/crossplane/satisfaction"
	docintent "github.com/eshu-hq/eshu/go/internal/projector/documentation"
	incidentcorrelation "github.com/eshu-hq/eshu/go/internal/projector/incident/correlation"
	"github.com/eshu-hq/eshu/go/internal/projector/incident/routing"
	projectorkubernetes "github.com/eshu-hq/eshu/go/internal/projector/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/projector/observability/coverage"
	"github.com/eshu-hq/eshu/go/internal/projector/observability/coverage/materialization"
	packagesource "github.com/eshu-hq/eshu/go/internal/projector/package/source"
	"github.com/eshu-hq/eshu/go/internal/projector/sbom/attestation"
	projectorsecurity "github.com/eshu-hq/eshu/go/internal/projector/security"
	"github.com/eshu-hq/eshu/go/internal/projector/service/catalog"
	"github.com/eshu-hq/eshu/go/internal/projector/supply/chain/impact"
	projectortfcatalog "github.com/eshu-hq/eshu/go/internal/projector/terraform/catalog"
	projectorworkitem "github.com/eshu-hq/eshu/go/internal/projector/workitem"
	workload "github.com/eshu-hq/eshu/go/internal/projector/workload/cloud"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// appendScopeGenerationReducerIntents appends the scope-generation-level reducer
// intents — correlation, materialization, and projection follow-ups that key off
// the full input-fact set for one scope generation rather than a single fact.
// Each builder returns at most one scope-keyed intent and the order here is not
// significant: the caller sorts the assembled intents deterministically before
// enqueue. Keeping this sequence in its own file keeps runtime.go's projection
// assembly under the file-size cap as new provider materialization paths land.
//
// It builds one shared reducerIntentFactIndex over inputFacts and passes it to
// every builder below instead of the raw slice (issue #4875): inputFacts is
// immutable once a scope generation is claimed for projection, so all 58
// builders can safely share the same read-only lookup. intent.NewFactLookup
// builds that lookup in two O(N) passes, first counting facts per kind and then
// filling exact-capacity position slices. Root builds it once so each builder
// can select its trigger facts without rescanning or rebuilding the index.
func appendScopeGenerationReducerIntents(
	intents []ReducerIntent,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	inputFacts []facts.Envelope,
) []ReducerIntent {
	index := newReducerIntentFactIndex(inputFacts)
	add := func(intent ReducerIntent, ok bool) {
		if ok {
			intents = append(intents, intent)
		}
	}

	add(packagesource.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(awsdrift.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(multidrift.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(resource.BuildMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectorgcp.BuildResourceMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectorgcp.BuildRelationshipMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectorgcp.BuildIAMBindingReadModelReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectorazure.BuildResourceMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectorazure.BuildRelationshipMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(inventory.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(workload.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(ec2.BuildInstanceNodeMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(relationship.BuildMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(awsimage.BuildMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(awsownership.BuildOwnershipCorrelationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectortfstate.BuildTerraformStateCloudMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectordns.BuildDNSRecordMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectortfcatalog.BuildTerraformCatalogProjectionReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectorcloudflare.BuildCloudflareResourceMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(docintent.BuildMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	add(projectorworkitem.BuildReadModelReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup))
	if intent, ok := materialization.BuildObservabilityCoverageMaterializationReducerIntent(scopeValue, generation, index.lookup); ok {
		intents = append(intents, intent)
	}
	// #12436: each read-model lane's single builder emits either its
	// fact-triggered intent or, for a complete non-first generation of an
	// eligible collector with zero lane facts, a zero-refresh intent. Mutual
	// exclusion is enforced inside the leaf so both never emit for the same
	// generation (they share one work_item_id: same Domain and EntityKey).
	add(coverage.BuildObservabilityCoverageCorrelationReducerIntent(scopeValue, generation, index.lookup))
	add(routing.BuildReducerIntent(scopeValue, generation, index.lookup))
	if intent, ok := incidentcorrelation.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := taint.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := interproc.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := summary.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := iamtrust.BuildIAMCanAssumeMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := iamperform.BuildIAMCanPerformMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := iamescalation.BuildIAMEscalationMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := s3.BuildLogsToMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := s3.BuildExternalPrincipalGrantMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := rds.BuildPostureMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := ec2.BuildInstanceIdentityMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorssm.BuildHostInventoryMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := ec2.BuildUsesProfileMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := iamprofile.BuildIAMInstanceProfileRoleMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := ec2.BuildInternetExposureMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := ec2.BuildBlockDeviceKMSPostureMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := s3.BuildInternetExposureMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := containerimageidentity.BuildContainerImageIdentityReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := correlation.BuildReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := attestation.BuildSBOMAttestationAttachmentReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := catalog.BuildServiceCatalogCorrelationReducerIntent(scopeValue, generation, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := posture.BuildSecretsIAMTrustChainReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := impact.BuildSupplyChainImpactReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	intents = append(intents, projectorsecurity.BuildSecurityAlertReconciliationReducerIntents(scopeValue.ScopeID, generation.GenerationID, index.lookup)...)
	if intent, ok := projectorkubernetes.BuildCorrelationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorkubernetes.BuildWorkloadMaterializationReducerIntent(scopeValue, generation, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorkubernetes.BuildNamespaceMaterializationReducerIntent(scopeValue, generation, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorkubernetes.BuildCorrelationMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorkubernetes.BuildTopologyMaterializationReducerIntent(scopeValue, generation, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorcrossplanesatisfaction.BuildCrossplaneSatisfiedByMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorsecurity.BuildSecurityGroupEndpointMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorsecurity.BuildSecurityGroupRuleMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorsecurity.BuildSecurityGroupReachabilityMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	if intent, ok := projectorsecurity.BuildCloudSecurityFindingMaterializationReducerIntent(scopeValue.ScopeID, generation.GenerationID, index.lookup); ok {
		intents = append(intents, intent)
	}
	return intents
}
