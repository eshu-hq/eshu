// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	iamcan "github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/permissions"
	servicecatalog "github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossscope "github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	secretsiam "github.com/eshu-hq/eshu/go/internal/reducer/security/secret/access"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	workloadinstance "github.com/eshu-hq/eshu/go/internal/reducer/workload/instance"

	// claimGatedDomainsWithoutAClaimGate lists reducer domains that return a
	// readiness-gate miss from their handler but have NO row in
	// reducerClaimReadinessRequirementsSQL, so nothing stops the intent being
	// claimed before its upstream phase publishes. The handler's own
	// ReadinessLookup is their only defense.
	//
	// That is strictly worse than the two-layer arrangement every other readiness
	// domain has, and it is the shape #5047 called "the wide-open case" when GCP
	// relationship materialization was in it. Enrolling the class in
	// nonCountingReducerRetryFailureClasses (#5046) stops the miss dead-lettering
	// the intent, which is an improvement on its own, but it does not add the
	// missing claim gate.
	//
	// Listing the gap here rather than leaving it implicit: adding a CTE row
	// changes claim-time behaviour for a domain and needs its own claim-path proof,
	// which is a different change from enrolling a failure class.
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
)

var claimGatedDomainsWithoutAClaimGate = map[string]string{
	// Surfaced by the #6014 review: this domain was missing from the set while
	// the guard passed, because secrets_iam_endpoint_not_ready does not follow
	// the <domain>_nodes_not_ready convention and was skipped unplaced.
	//
	// Unlike the others here, a claim-time row could not express this gate as
	// the CTE is shaped today. checkEndpointReadiness gates on the distinct
	// endpoint uids of the EXTRACTED edges, across TWO keyspaces
	// (kubernetes_workload_uid and cloud_resource_uid); a CTE row carries one
	// keyspace and an acceptance unit derived from the payload, and the uids
	// are not known until after extraction. Closing this needs a different
	// claim-time shape, not another row.
	"secrets_iam_graph_projection": "gates on post-extraction endpoint uids across two keyspaces " +
		"(kubernetes_workload_uid and cloud_resource_uid) in " +
		"SecretsIAMGraphProjectionHandler.checkEndpointReadiness, which a single-keyspace " +
		"payload-derived CTE row cannot express",
	// #6184: waits on cross_repo_evidence/backward_evidence_committed via
	// CrossRepoRelationshipHandler.Resolve before resolving or activating.
	// No claim-time row names that keyspace yet; adding one changes
	// claim-time behaviour and needs its own claim-path proof, so the handler
	// gate stays the only defense until that lands.
	"deployment_mapping": "waits on cross_repo_evidence/backward_evidence_committed " +
		"via CrossRepoRelationshipHandler.Resolve before resolving or activating; no " +
		"claim-time row names that keyspace yet",
	// #6184: waits on relationship_generations.status = 'active' for the own
	// scope via ownResolutionGenerationReady before the resolved read. A
	// claim-time row cannot key relationship generation activation as shaped
	// today, so the handler gate stays the only defense until a claim-time
	// shape for it exists. Deliberately own-scope only: foreign scopes are
	// undiscoverable before the read itself, so gating on them would be
	// circular.
	"deployable_unit_correlation": "waits on own relationship generation activation " +
		"via ownResolutionGenerationReady before the resolved read, which a " +
		"single-keyspace payload-derived CTE row cannot express",
	// #6184: waits on the same fence inside the workload materialization
	// input loader (CorrelatedWorkloadProjectionInputLoader), which merges
	// the same two resolved feeds. Same single-defense shape and reason as
	// deployable_unit_correlation above.
	"workload_materialization": "waits on own relationship generation activation " +
		"via ownResolutionGenerationReady before the resolved read, which a " +
		"single-keyspace payload-derived CTE row cannot express",
	// #7258: waits on the corpus-wide relationship fence (every active scope's
	// current relationship generation active) through the fused by-repos read
	// in attachServiceRelationshipEvidence, before any write. The awaited
	// condition spans every scope, not this intent's payload keyspace, so the
	// handler defer is the only defense, as for the two domains above.
	"security_alert_reconciliation": "waits on the supply_chain_impact fact_work_items row of " +
		"the same scope generation (SecurityAlertReconciliationHandler.resolveImpactWait); the " +
		"awaited producer is a queue row, not a graph phase, so no graph_projection_phase_state " +
		"CTE row can express it, and the same-scope conflict key fences it only while claimed " +
		"or running",
	"service_catalog_correlation": "waits on the corpus-wide relationship generation " +
		"fence via the fused GetResolvedRelationshipsForReposWithCorpusFence read " +
		"before any write, which a single-keyspace payload-derived CTE row cannot express",
}

// TestReadinessDomainsWithoutAClaimGateAreTheKnownSet keeps the gap from
// growing quietly.
//
// It compares the domains named in the claim-time readiness CTE against the
// domains whose handlers return an enrolled readiness class, and requires any
// difference to be already listed above with a reason. A new readiness domain
// that lands without a claim gate fails here instead of silently relying on a
// single layer of defense.
func TestReadinessDomainsWithoutAClaimGateAreTheKnownSet(t *testing.T) {
	t.Parallel()

	gated := claimGatedDomains(t)
	if len(gated) == 0 {
		t.Fatal("parsed no domains out of the readiness CTE; the scan is broken, not the CTE")
	}

	// Unreadable classes are the enrollment guard's business, not this test's;
	// it reports them so they cannot pass silently there.
	classes, _ := readinessFailureClassesInReducer(t)

	var ungated, unplaceable []string
	for class := range classes {
		domain, placed := domainForReadinessClass(class)
		if !placed {
			unplaceable = append(unplaceable, class)
			continue
		}
		if domain == "" || gated[domain] {
			continue
		}
		// A class name is not a domain name. aws_relationship_ec2_instance_
		// nodes_not_ready, for example, is a sub-readiness INSIDE
		// aws_relationship_materialization, not a domain of its own. Validating
		// against the real domain enum keeps the guard from inventing a domain
		// out of a class name and then reporting it as ungated.
		if _, err := reducer.ParseDomain(domain); err != nil {
			continue
		}
		if _, known := claimGatedDomainsWithoutAClaimGate[domain]; known {
			continue
		}
		ungated = append(ungated, domain+" (class "+class+")")
	}
	sort.Strings(ungated)
	sort.Strings(unplaceable)

	// A class this scan cannot place is NOT a class it may ignore: it would be
	// dropped from the comparison entirely and the guard would report a clean
	// known-gap set it never actually checked.
	if len(unplaceable) > 0 {
		t.Errorf(
			"readiness classes this guard cannot map to a domain:\n  %s\n"+
				"They are silently excluded from the claim-gate comparison. Name the class "+
				"<domain>_nodes_not_ready, or add it to readinessClassOwningDomain (use \"\" when "+
				"no single domain owns it, with the reason).",
			strings.Join(unplaceable, "\n  "),
		)
	}

	if len(ungated) > 0 {
		t.Fatalf(
			"reducer domains returning a readiness-gate miss with NO row in "+
				"reducerClaimReadinessRequirementsSQL:\n  %s\n"+
				"Their handler's ReadinessLookup is the only defense, so an intent can be claimed "+
				"before its upstream phase publishes. Add the claim-time row, or add the domain to "+
				"claimGatedDomainsWithoutAClaimGate with the reason it is acceptable.",
			strings.Join(ungated, "\n  "),
		)
	}

	// The known-gap list must not outlive the gap it documents.
	for domain := range claimGatedDomainsWithoutAClaimGate {
		if gated[domain] {
			t.Errorf(
				"%s is listed in claimGatedDomainsWithoutAClaimGate but now HAS a claim-time row; "+
					"drop the entry so the list keeps meaning what it says",
				domain,
			)
		}
	}
}

func claimGatedDomains(t *testing.T) map[string]bool {
	t.Helper()

	domains := map[string]bool{}
	for _, match := range regexp.MustCompile(`\('([a-z0-9_]+)',`).
		FindAllStringSubmatch(reducerClaimReadinessRequirementsSQL(), -1) {
		domains[match[1]] = true
	}
	return domains
}

// domainForReadinessClass maps a "<domain>_nodes_not_ready" class back to a
// candidate reducer domain name. The caller validates the result against
// reducer.ParseDomain, because several classes name a sub-readiness within a
// domain rather than a domain. Classes that do not follow the convention
// return "" and are skipped rather than guessed at.
// readinessClassOwningDomain maps the readiness classes whose NAME does not
// encode their domain. The convention is `<domain>_nodes_not_ready`; anything
// outside it has to be declared here, because a class this scan cannot place is
// a class this guard cannot check.
//
// Both entries were being skipped in silence before the #6014 review: the old
// helper returned "" for a name that did not match the suffix, and the caller
// treated "" as "nothing to check" rather than "I could not tell".
var readinessClassOwningDomain = map[string]string{
	// Handler-only gate — no row in reducerClaimReadinessRequirementsSQL. This
	// is the entry whose absence made the known-gap set look complete when it
	// was not.
	secretsiam.SecretsIAMEndpointNotReadyFailureClass: string(reducer.DomainSecretsIAMGraphProjection),

	// Deliberately owned by NO single domain: this is the shared readiness a
	// consumer in any domain returns while a producer in another scope is still
	// running, so there is no one claim-time row it could map to. Empty string
	// means "placed, and placed nowhere" — distinct from "could not place".
	crossscope.ProducerNotReadyFailureClass: "",
	// #6184: cross-repo resolution defers inside deployment_mapping until
	// backward evidence commits. The class name does not follow the
	// <domain>_nodes_not_ready convention, so it is placed here explicitly.
	crossrepo.CrossRepoBackwardEvidenceNotReadyFailureClass: string(reducer.DomainDeploymentMapping),
	// #6184: deployable-unit correlation defers until the scope's own
	// relationship generation activates. Placed on its handler's domain
	// explicitly for the same naming reason.
	correlation.DeployableUnitCorrelationResolutionNotReadyFailureClass:    string(reducer.DomainDeployableUnitCorrelation),
	dependency.DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass: string(reducer.DomainDeployableUnitCorrelation),
	// #6184: workload projection inputs defer on the same fence inside the
	// workload materialization input loader. Placed on that domain explicitly
	// for the same naming reason.
	correlation.WorkloadMaterializationResolutionNotReadyFailureClass: string(reducer.DomainWorkloadMaterialization),
	// #6759: the deployment-source write guard defers the same domain when the
	// deploy Repository node is not yet committed. The node belongs to another
	// scope's repo_dependency write, so no claim-time row keyed on this
	// intent's own payload can express it.
	workload.WorkloadMaterializationDeploymentSourceTargetNotReadyFailureClass: string(reducer.DomainWorkloadMaterialization),
	// #7268: the shared-edge writer's target guard defers
	// deployable_unit_correlation, the only caller whose miss reaches a
	// fact_work_items attempt budget. The absent endpoint Repository belongs
	// to another scope's materialization, so no claim-time row keyed on this
	// intent's own payload can express it.
	workload.SharedEdgeTargetNotReadyFailureClass: string(reducer.DomainDeployableUnitCorrelation),
	// #7258: service catalog correlation defers on the relationship corpus
	// fence inside its handler, before any write. The fence spans every
	// active scope's relationship generation, not this intent's payload
	// keyspace, so no claim-time row expresses it. Placed on its handler's
	// domain explicitly because the name does not follow the
	// <domain>_nodes_not_ready convention.
	servicecatalog.ServiceCatalogCorrelationResolutionNotReadyFailureClass: string(reducer.DomainServiceCatalogCorrelation),
	// #7816: the awaited producer is another domain's fact_work_items row
	// (workload_materialization at each correlated repository's active
	// generation), which no claim-time phase row expresses. The handler
	// defer is bounded instead.
	servicecatalog.RuntimeNotReadyFailureClass: string(reducer.DomainServiceCatalogCorrelation),
	// #8827: the awaited producer is the supply_chain_impact fact_work_items
	// row of the same scope generation, not a graph phase, so no
	// graph_projection_phase_state claim row expresses it. The same-scope
	// conflict key already fences a claimed or running producer at claim time;
	// the handler probe covers pending and retrying, and is non-counting.
	securityalert.ImpactNotReadyFailureClass: string(reducer.DomainSecurityAlertReconciliation),
	// #6785: cross-scope waits inside handlers that already carry their own
	// scope's cloud_resource_uid claim row. The awaited endpoint lives in
	// another scope (sibling-service targets, repository WorkloadInstance), so
	// no claim-time row can express it; the handler defer is bounded instead.
	iamcan.IAMCanPerformTargetNotReadyFailureClass:  string(reducer.DomainIAMCanPerformMaterialization),
	cloud.AWSRelationshipTargetNotReadyFailureClass: string(reducer.DomainAWSRelationshipMaterialization),
	workloadinstance.NotReadyFailureClass:           string(reducer.DomainWorkloadCloudRelationshipMaterialization),
	// #6887: the cloud-resource retract's admission-drain fence. Returned by
	// the aws_, gcp_ and azure_resource_materialization handlers alike, and
	// the awaited condition is deployment-wide (no scope's active generation
	// may have a nonterminal cloud_inventory_admission item), which a
	// single-scope payload-derived CTE row cannot express. Placed nowhere,
	// like CrossScopeProducerNotReadyFailureClass; the handler defer is the
	// defense and is non-counting.
	cloud.CloudAdmissionNotReadyFailureClass: "",
	// #6923: the value-flow refresh singleton's input-liveness fence. The
	// awaited condition spans eight domains (six fact_work_items queue
	// domains plus two shared-projection intent domains) across every active
	// generation, not one scope's payload-derived keyspace, so no claim-time
	// CTE row can express it. Placed nowhere, like
	// CloudAdmissionNotReadyFailureClass; the handler's own pre-load fence
	// is the defense and is non-counting.
	crossscope.ValueFlowInputsNotReadyFailureClass: "",
	// #6686: the not-yet-active generation deferral. The shared
	// GenerationFreshnessCheck returns it for any domain's intent whose
	// generation is newer than the active one and still pending, so no single
	// domain owns it and no graph_projection_phase_state row expresses
	// "the projector has acked this generation". Placed nowhere; the runtime
	// check is the defense and is non-counting.
	reducercontract.GenerationActivationNotReadyFailureClass: "",
}

// domainForReadinessClass returns the domain owning class, and whether it could
// place the class at all. The second value is the point: an unplaceable class
// must fail the guard rather than slip through as an empty domain.
func domainForReadinessClass(class string) (string, bool) {
	if domain, ok := readinessClassOwningDomain[class]; ok {
		return domain, true
	}
	trimmed, ok := strings.CutSuffix(class, "_nodes_not_ready")
	if !ok {
		return "", false
	}
	return trimmed + "_materialization", true
}
