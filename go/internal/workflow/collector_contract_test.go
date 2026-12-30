// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflow

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestCollectorContractForGitIncludesAcceptedCanonicalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorGit)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorGit)
	}
	want := []readiness.Keyspace{
		readiness.KeyspaceCodeEntitiesUID,
		readiness.KeyspaceDeployableUnitUID,
		readiness.KeyspaceServiceUID,
	}
	if !reflect.DeepEqual(contract.CanonicalKeyspaces, want) {
		t.Fatalf("CanonicalKeyspaces = %#v, want %#v", contract.CanonicalKeyspaces, want)
	}
}

func TestRequiredPhasesForCollectorIncludesGitDeployableUnitGate(t *testing.T) {
	t.Parallel()

	requirements := RequiredPhasesForCollector(scope.CollectorGit)
	want := []PhaseRequirement{
		{
			Keyspace:  readiness.KeyspaceCodeEntitiesUID,
			PhaseName: readiness.PhaseCanonicalNodesCommitted,
			Required:  true,
		},
		{
			Keyspace:  readiness.KeyspaceCodeEntitiesUID,
			PhaseName: readiness.PhaseSemanticNodesCommitted,
			Required:  true,
		},
		{
			Keyspace:  readiness.KeyspaceDeployableUnitUID,
			PhaseName: readiness.PhaseDeployableUnitCorrelation,
			Required:  true,
		},
		{
			Keyspace:  readiness.KeyspaceServiceUID,
			PhaseName: readiness.PhaseCanonicalNodesCommitted,
			Required:  true,
		},
		{
			Keyspace:         readiness.KeyspaceServiceUID,
			PhaseName:        readiness.PhaseDeploymentMapping,
			Required:         true,
			DeadLetterDomain: reducer.DomainDeploymentMapping,
		},
		{
			Keyspace:         readiness.KeyspaceServiceUID,
			PhaseName:        readiness.PhaseWorkloadMaterialization,
			Required:         true,
			DeadLetterDomain: reducer.DomainWorkloadMaterialization,
		},
	}
	if !reflect.DeepEqual(requirements, want) {
		t.Fatalf("RequiredPhasesForCollector(git) = %#v, want %#v", requirements, want)
	}
}

func TestRequiredPhasesForCollectorMatchesTerraformStateReducerContract(t *testing.T) {
	t.Parallel()

	requirements := RequiredPhasesForCollector(scope.CollectorTerraformState)
	want := []PhaseRequirement{
		{
			Keyspace:  readiness.KeyspaceTerraformResourceUID,
			PhaseName: readiness.PhaseCanonicalNodesCommitted,
			Required:  true,
		},
		{
			Keyspace:  readiness.KeyspaceTerraformModuleUID,
			PhaseName: readiness.PhaseCanonicalNodesCommitted,
			Required:  true,
		},
	}
	if !reflect.DeepEqual(requirements, want) {
		t.Fatalf("RequiredPhasesForCollector(terraform_state) = %#v, want %#v", requirements, want)
	}
}

func TestCollectorContractForAWSHasNoOperationalGraphReadinessUntilProjectionLands(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorAWS)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorAWS)
	}
	if got := len(contract.CanonicalKeyspaces); got != 0 {
		t.Fatalf("AWS CanonicalKeyspaces = %#v, want empty until cloud-resource graph projection is implemented", contract.CanonicalKeyspaces)
	}
	if got := len(contract.RequiredPhases); got != 0 {
		t.Fatalf("AWS RequiredPhases = %#v, want empty until cloud-resource graph projection is implemented", contract.RequiredPhases)
	}
}

func TestCollectorContractForGCPHasNoOperationalGraphReadinessUntilProjectionLands(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorGCP)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorGCP)
	}
	if contract.CollectorKind != scope.CollectorGCP {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorGCP)
	}
	if got := len(contract.CanonicalKeyspaces); got != 0 {
		t.Fatalf("GCP CanonicalKeyspaces = %#v, want empty until GCP graph projection is implemented", contract.CanonicalKeyspaces)
	}
	if got := len(contract.RequiredPhases); got != 0 {
		t.Fatalf("GCP RequiredPhases = %#v, want empty until GCP graph projection is implemented", contract.RequiredPhases)
	}
}

func TestCollectorContractForAzureHasNoOperationalGraphReadinessUntilProjectionLands(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorAzure)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorAzure)
	}
	if contract.CollectorKind != scope.CollectorAzure {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorAzure)
	}
	if got := len(contract.CanonicalKeyspaces); got != 0 {
		t.Fatalf("Azure CanonicalKeyspaces = %#v, want empty until Azure graph projection is implemented", contract.CanonicalKeyspaces)
	}
	if got := len(contract.RequiredPhases); got != 0 {
		t.Fatalf("Azure RequiredPhases = %#v, want empty until Azure graph projection is implemented", contract.RequiredPhases)
	}
}

func TestCollectorContractForCloudflareHasNoOperationalGraphReadinessUntilProjectionLands(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorCloudflare)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorCloudflare)
	}
	if contract.CollectorKind != scope.CollectorCloudflare {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorCloudflare)
	}
	if got := len(contract.CanonicalKeyspaces); got != 0 {
		t.Fatalf("Cloudflare CanonicalKeyspaces = %#v, want empty until Cloudflare graph projection is implemented", contract.CanonicalKeyspaces)
	}
	if got := len(contract.RequiredPhases); got != 0 {
		t.Fatalf("Cloudflare RequiredPhases = %#v, want empty until Cloudflare graph projection is implemented", contract.RequiredPhases)
	}
}

func TestCollectorContractForCICDRunHasNoOperationalGraphReadinessUntilProjectionLands(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorCICDRun)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorCICDRun)
	}
	if got := len(contract.CanonicalKeyspaces); got != 0 {
		t.Fatalf("CICDRun CanonicalKeyspaces = %#v, want empty until reducer projection is implemented", contract.CanonicalKeyspaces)
	}
	if got := len(contract.RequiredPhases); got != 0 {
		t.Fatalf("CICDRun RequiredPhases = %#v, want empty until reducer projection is implemented", contract.RequiredPhases)
	}
}

func TestRequiredPhasesForCollectorIncludesWebhookAnchorGate(t *testing.T) {
	t.Parallel()

	requirements := RequiredPhasesForCollector(scope.CollectorWebhook)
	want := []PhaseRequirement{
		{
			Keyspace:  readiness.KeyspaceWebhookEventUID,
			PhaseName: readiness.PhaseCanonicalNodesCommitted,
			Required:  true,
		},
		{
			Keyspace:  readiness.KeyspaceWebhookEventUID,
			PhaseName: readiness.PhaseCrossSourceAnchorReady,
			Required:  true,
		},
	}
	if !reflect.DeepEqual(requirements, want) {
		t.Fatalf("RequiredPhasesForCollector(webhook) = %#v, want %#v", requirements, want)
	}
}

func TestCollectorContractForWebhookIncludesAcceptedCanonicalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorWebhook)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorWebhook)
	}
	want := []readiness.Keyspace{
		readiness.KeyspaceWebhookEventUID,
	}
	if !reflect.DeepEqual(contract.CanonicalKeyspaces, want) {
		t.Fatalf("CanonicalKeyspaces = %#v, want %#v", contract.CanonicalKeyspaces, want)
	}
}

func TestCollectorContractForDocumentationHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorDocumentation)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorDocumentation)
	}
	if contract.CollectorKind != scope.CollectorDocumentation {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorDocumentation)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty for schema-only documentation slice", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty for schema-only documentation slice", contract.RequiredPhases)
	}
}

func TestCollectorContractForOCIRegistryHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorOCIRegistry)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorOCIRegistry)
	}
	if contract.CollectorKind != scope.CollectorOCIRegistry {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorOCIRegistry)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty for fact-only OCI registry slice", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty for fact-only OCI registry slice", contract.RequiredPhases)
	}
}

func TestCollectorContractForPackageRegistryHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorPackageRegistry)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorPackageRegistry)
	}
	if contract.CollectorKind != scope.CollectorPackageRegistry {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorPackageRegistry)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty for fact-only package registry slice", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty for fact-only package registry slice", contract.RequiredPhases)
	}
}

func TestCollectorContractForVulnerabilityIntelligenceHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorVulnerabilityIntelligence)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorVulnerabilityIntelligence)
	}
	if contract.CollectorKind != scope.CollectorVulnerabilityIntelligence {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorVulnerabilityIntelligence)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty for fact-only vulnerability intelligence slice", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty for fact-only vulnerability intelligence slice", contract.RequiredPhases)
	}
}

func TestCollectorContractForScannerWorkerHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorScannerWorker)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorScannerWorker)
	}
	if contract.CollectorKind != scope.CollectorScannerWorker {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorScannerWorker)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty because scanner workers emit source facts only", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty because reducers own scanner-derived truth", contract.RequiredPhases)
	}
}

func TestCollectorContractForVaultLiveHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorVaultLive)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorVaultLive)
	}
	if contract.CollectorKind != scope.CollectorVaultLive {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorVaultLive)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty because Vault live emits source facts only", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty because reducers own secrets/IAM truth", contract.RequiredPhases)
	}
}

func TestCollectorContractForSecurityAlertHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorSecurityAlert)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorSecurityAlert)
	}
	if contract.CollectorKind != scope.CollectorSecurityAlert {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorSecurityAlert)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty because provider security alerts emit source facts only", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty because reducers own alert impact truth", contract.RequiredPhases)
	}
}

func TestCollectorContractForPagerDutyHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorPagerDuty)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorPagerDuty)
	}
	if contract.CollectorKind != scope.CollectorPagerDuty {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorPagerDuty)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty because PagerDuty emits incident evidence only", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty because reducers own incident context truth", contract.RequiredPhases)
	}
}

func TestCollectorContractForJiraHasNoOperationalKeyspaces(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorJira)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorJira)
	}
	if contract.CollectorKind != scope.CollectorJira {
		t.Fatalf("CollectorKind = %q, want %q", contract.CollectorKind, scope.CollectorJira)
	}
	if len(contract.CanonicalKeyspaces) != 0 {
		t.Fatalf("CanonicalKeyspaces = %#v, want empty because Jira emits source facts only", contract.CanonicalKeyspaces)
	}
	if len(contract.RequiredPhases) != 0 {
		t.Fatalf("RequiredPhases = %#v, want empty because reducers own work-item truth", contract.RequiredPhases)
	}
}

func TestCollectorContractForReturnsClonedSlices(t *testing.T) {
	t.Parallel()

	contract, ok := CollectorContractFor(scope.CollectorGit)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) found = false, want true", scope.CollectorGit)
	}
	contract.CanonicalKeyspaces[0] = readiness.KeyspaceCloudResourceUID
	contract.RequiredPhases[0] = PhaseRequirement{
		Keyspace:  readiness.KeyspaceCodeEntitiesUID,
		PhaseName: readiness.PhaseSemanticNodesCommitted,
		Required:  true,
	}

	fresh, ok := CollectorContractFor(scope.CollectorGit)
	if !ok {
		t.Fatalf("CollectorContractFor(%q) fresh found = false, want true", scope.CollectorGit)
	}
	if got, want := fresh.CanonicalKeyspaces[0], readiness.KeyspaceCodeEntitiesUID; got != want {
		t.Fatalf("fresh CanonicalKeyspaces[0] = %q, want %q", got, want)
	}
	if got, want := fresh.RequiredPhases[0].PhaseName, readiness.PhaseCanonicalNodesCommitted; got != want {
		t.Fatalf("fresh RequiredPhases[0].PhaseName = %q, want %q", got, want)
	}
}

// TestCollectorKindsRequiringPhaseCodeCanonicalNodes pins the code-bearing
// collector set the canonical-code quiescence gate scopes to (#7133). It is
// derived from the collector contracts, so a collector that starts requiring
// code_entities_uid canonical nodes joins the gate without a hand-kept list.
func TestCollectorKindsRequiringPhaseCodeCanonicalNodes(t *testing.T) {
	t.Parallel()

	got := CollectorKindsRequiringPhase(
		readiness.KeyspaceCodeEntitiesUID,
		readiness.PhaseCanonicalNodesCommitted,
	)
	if want := []scope.CollectorKind{scope.CollectorGit}; !reflect.DeepEqual(got, want) {
		t.Fatalf("CollectorKindsRequiringPhase(code_entities_uid, canonical_nodes_committed) = %#v, want %#v", got, want)
	}

	// Cross-check against every contract: a kind is returned exactly when its
	// contract requires that phase.
	returned := make(map[scope.CollectorKind]bool, len(got))
	for _, kind := range got {
		returned[kind] = true
	}
	for _, kind := range scope.AllCollectorKinds() {
		requires := false
		for _, requirement := range RequiredPhasesForCollector(kind) {
			if requirement.Required &&
				requirement.Keyspace == readiness.KeyspaceCodeEntitiesUID &&
				requirement.PhaseName == readiness.PhaseCanonicalNodesCommitted {
				requires = true
			}
		}
		if requires != returned[kind] {
			t.Fatalf("collector %q requires phase = %v, returned = %v", kind, requires, returned[kind])
		}
	}
}

func TestCollectorKindsRequiringPhaseUnknownPhaseIsEmpty(t *testing.T) {
	t.Parallel()

	got := CollectorKindsRequiringPhase(readiness.Keyspace("no_such_keyspace"), readiness.PhaseCanonicalNodesCommitted)
	if len(got) != 0 {
		t.Fatalf("CollectorKindsRequiringPhase(unknown) = %#v, want empty", got)
	}
}
