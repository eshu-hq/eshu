// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scope

import (
	"testing"

	sdkscope "github.com/eshu-hq/eshu-sdk/runtimecontract/scope"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var (
	_ *CollectorKind          = (*sdkscope.CollectorKind)(nil)
	_ *GenerationStatus       = (*sdkscope.GenerationStatus)(nil)
	_ *IngestionScope         = (*sdkscope.IngestionScope)(nil)
	_ *ScopeGeneration        = (*sdkscope.ScopeGeneration)(nil)
	_ *ScopeKind              = (*sdkscope.ScopeKind)(nil)
	_ *SecurityAlertTargetSet = (*sdkscope.SecurityAlertTargetSet)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/scope",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/scope",
		Pins: map[string]sdklockstep.Pin{
			"CollectorAWS":                              {Local: CollectorAWS, SDK: sdkscope.CollectorAWS, Want: "aws"},
			"CollectorAzure":                            {Local: CollectorAzure, SDK: sdkscope.CollectorAzure, Want: "azure"},
			"CollectorCICDRun":                          {Local: CollectorCICDRun, SDK: sdkscope.CollectorCICDRun, Want: "ci_cd_run"},
			"CollectorCloudflare":                       {Local: CollectorCloudflare, SDK: sdkscope.CollectorCloudflare, Want: "cloudflare"},
			"CollectorDocumentation":                    {Local: CollectorDocumentation, SDK: sdkscope.CollectorDocumentation, Want: "documentation"},
			"CollectorGCP":                              {Local: CollectorGCP, SDK: sdkscope.CollectorGCP, Want: "gcp"},
			"CollectorGit":                              {Local: CollectorGit, SDK: sdkscope.CollectorGit, Want: "git"},
			"CollectorGrafana":                          {Local: CollectorGrafana, SDK: sdkscope.CollectorGrafana, Want: "grafana"},
			"CollectorJira":                             {Local: CollectorJira, SDK: sdkscope.CollectorJira, Want: "jira"},
			"CollectorKubernetesLive":                   {Local: CollectorKubernetesLive, SDK: sdkscope.CollectorKubernetesLive, Want: "kubernetes_live"},
			"CollectorLoki":                             {Local: CollectorLoki, SDK: sdkscope.CollectorLoki, Want: "loki"},
			"CollectorOCIRegistry":                      {Local: CollectorOCIRegistry, SDK: sdkscope.CollectorOCIRegistry, Want: "oci_registry"},
			"CollectorPackageRegistry":                  {Local: CollectorPackageRegistry, SDK: sdkscope.CollectorPackageRegistry, Want: "package_registry"},
			"CollectorPagerDuty":                        {Local: CollectorPagerDuty, SDK: sdkscope.CollectorPagerDuty, Want: "pagerduty"},
			"CollectorPrometheusMimir":                  {Local: CollectorPrometheusMimir, SDK: sdkscope.CollectorPrometheusMimir, Want: "prometheus_mimir"},
			"CollectorSBOMAttestation":                  {Local: CollectorSBOMAttestation, SDK: sdkscope.CollectorSBOMAttestation, Want: "sbom_attestation"},
			"CollectorScannerWorker":                    {Local: CollectorScannerWorker, SDK: sdkscope.CollectorScannerWorker, Want: "scanner_worker"},
			"CollectorSecurityAlert":                    {Local: CollectorSecurityAlert, SDK: sdkscope.CollectorSecurityAlert, Want: "security_alert"},
			"CollectorSemanticExtraction":               {Local: CollectorSemanticExtraction, SDK: sdkscope.CollectorSemanticExtraction, Want: "semantic_extraction"},
			"CollectorTempo":                            {Local: CollectorTempo, SDK: sdkscope.CollectorTempo, Want: "tempo"},
			"CollectorTerraformState":                   {Local: CollectorTerraformState, SDK: sdkscope.CollectorTerraformState, Want: "terraform_state"},
			"CollectorVaultLive":                        {Local: CollectorVaultLive, SDK: sdkscope.CollectorVaultLive, Want: "vault_live"},
			"CollectorVulnerabilityIntelligence":        {Local: CollectorVulnerabilityIntelligence, SDK: sdkscope.CollectorVulnerabilityIntelligence, Want: "vulnerability_intelligence"},
			"CollectorWebhook":                          {Local: CollectorWebhook, SDK: sdkscope.CollectorWebhook, Want: "webhook"},
			"GenerationStatusActive":                    {Local: GenerationStatusActive, SDK: sdkscope.GenerationStatusActive, Want: "active"},
			"GenerationStatusCompleted":                 {Local: GenerationStatusCompleted, SDK: sdkscope.GenerationStatusCompleted, Want: "completed"},
			"GenerationStatusFailed":                    {Local: GenerationStatusFailed, SDK: sdkscope.GenerationStatusFailed, Want: "failed"},
			"GenerationStatusPending":                   {Local: GenerationStatusPending, SDK: sdkscope.GenerationStatusPending, Want: "pending"},
			"GenerationStatusSuperseded":                {Local: GenerationStatusSuperseded, SDK: sdkscope.GenerationStatusSuperseded, Want: "superseded"},
			"GitRepositoryScopePrefix":                  {Local: GitRepositoryScopePrefix, SDK: sdkscope.GitRepositoryScopePrefix, Want: "git-repository-scope:"},
			"KindAccount":                               {Local: KindAccount, SDK: sdkscope.KindAccount, Want: "account"},
			"KindCICDRun":                               {Local: KindCICDRun, SDK: sdkscope.KindCICDRun, Want: "ci_cd_run"},
			"KindCluster":                               {Local: KindCluster, SDK: sdkscope.KindCluster, Want: "cluster"},
			"KindContainerRegistryRepository":           {Local: KindContainerRegistryRepository, SDK: sdkscope.KindContainerRegistryRepository, Want: "container_registry_repository"},
			"KindDocumentationSource":                   {Local: KindDocumentationSource, SDK: sdkscope.KindDocumentationSource, Want: "documentation_source"},
			"KindEventTrigger":                          {Local: KindEventTrigger, SDK: sdkscope.KindEventTrigger, Want: "event_trigger"},
			"KindJiraSite":                              {Local: KindJiraSite, SDK: sdkscope.KindJiraSite, Want: "jira_site"},
			"KindPackageRegistry":                       {Local: KindPackageRegistry, SDK: sdkscope.KindPackageRegistry, Want: "package_registry"},
			"KindPagerDutyAccount":                      {Local: KindPagerDutyAccount, SDK: sdkscope.KindPagerDutyAccount, Want: "pagerduty_account"},
			"KindRegion":                                {Local: KindRegion, SDK: sdkscope.KindRegion, Want: "region"},
			"KindRepository":                            {Local: KindRepository, SDK: sdkscope.KindRepository, Want: "repository"},
			"KindRepositoryRef":                         {Local: KindRepositoryRef, SDK: sdkscope.KindRepositoryRef, Want: "repository_ref"},
			"KindSBOMAttestation":                       {Local: KindSBOMAttestation, SDK: sdkscope.KindSBOMAttestation, Want: "sbom_attestation"},
			"KindScannerWorker":                         {Local: KindScannerWorker, SDK: sdkscope.KindScannerWorker, Want: "scanner_worker"},
			"KindSecurityAlert":                         {Local: KindSecurityAlert, SDK: sdkscope.KindSecurityAlert, Want: "security_alert"},
			"KindStateSnapshot":                         {Local: KindStateSnapshot, SDK: sdkscope.KindStateSnapshot, Want: "state_snapshot"},
			"KindVaultCluster":                          {Local: KindVaultCluster, SDK: sdkscope.KindVaultCluster, Want: "vault_cluster"},
			"KindVulnerabilityIntelligence":             {Local: KindVulnerabilityIntelligence, SDK: sdkscope.KindVulnerabilityIntelligence, Want: "vulnerability_intelligence"},
			"MaxRecordedStreamDroppedPaths":             {Local: MaxRecordedStreamDroppedPaths, SDK: sdkscope.MaxRecordedStreamDroppedPaths, Want: 32},
			"ReconcileReasonReindexRequested":           {Local: ReconcileReasonReindexRequested, SDK: sdkscope.ReconcileReasonReindexRequested, Want: "reindex_requested"},
			"ReconcileReasonRepositoryReindexRequested": {Local: ReconcileReasonRepositoryReindexRequested, SDK: sdkscope.ReconcileReasonRepositoryReindexRequested, Want: "repository_reindex_requested"},
			"ReconcileReasonRequestStale":               {Local: ReconcileReasonRequestStale, SDK: sdkscope.ReconcileReasonRequestStale, Want: "reconcile_request_stale"},
			"SecurityAlertTargetSetHashPayloadKey":      {Local: SecurityAlertTargetSetHashPayloadKey, SDK: sdkscope.SecurityAlertTargetSetHashPayloadKey, Want: "security_alert_target_set_hash"},
			"SecurityAlertTargetSetPayloadKey":          {Local: SecurityAlertTargetSetPayloadKey, SDK: sdkscope.SecurityAlertTargetSetPayloadKey, Want: "security_alert_target_set"},
			"TriggerKindSnapshot":                       {Local: TriggerKindSnapshot, SDK: sdkscope.TriggerKindSnapshot, Want: "snapshot"},
		},
	})

	if len(AllCollectorKinds()) != len(sdkscope.AllCollectorKinds()) || len(AllCollectorKinds()) == 0 {
		t.Fatalf("AllCollectorKinds() len = %d, want %d", len(AllCollectorKinds()), len(sdkscope.AllCollectorKinds()))
	}
	got, err := NewTerraformStateSnapshotScope("repo-1", "s3", "s3://bucket/state.tfstate", nil)
	want, wantErr := sdkscope.NewTerraformStateSnapshotScope("repo-1", "s3", "s3://bucket/state.tfstate", nil)
	if err != nil || wantErr != nil || got.ScopeID != want.ScopeID || got.ScopeKind != "state_snapshot" {
		t.Fatalf("NewTerraformStateSnapshotScope() = (%q, %q, %v), want (%q, %q, %v)", got.ScopeID, got.ScopeKind, err, want.ScopeID, "state_snapshot", wantErr)
	}
}
