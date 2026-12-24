// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scope

import sdkscope "github.com/eshu-hq/eshu-sdk/runtimecontract/scope"

// CollectorKind aliases sdkscope.CollectorKind for core callers.
type CollectorKind = sdkscope.CollectorKind

// Constants aliasing sdkscope for core callers.
const (
	CollectorAWS                       = sdkscope.CollectorAWS
	CollectorAzure                     = sdkscope.CollectorAzure
	CollectorCICDRun                   = sdkscope.CollectorCICDRun
	CollectorCloudflare                = sdkscope.CollectorCloudflare
	CollectorDocumentation             = sdkscope.CollectorDocumentation
	CollectorGCP                       = sdkscope.CollectorGCP
	CollectorGit                       = sdkscope.CollectorGit
	CollectorGrafana                   = sdkscope.CollectorGrafana
	CollectorJira                      = sdkscope.CollectorJira
	CollectorKubernetesLive            = sdkscope.CollectorKubernetesLive
	CollectorLoki                      = sdkscope.CollectorLoki
	CollectorOCIRegistry               = sdkscope.CollectorOCIRegistry
	CollectorPackageRegistry           = sdkscope.CollectorPackageRegistry
	CollectorPagerDuty                 = sdkscope.CollectorPagerDuty
	CollectorPrometheusMimir           = sdkscope.CollectorPrometheusMimir
	CollectorSBOMAttestation           = sdkscope.CollectorSBOMAttestation
	CollectorScannerWorker             = sdkscope.CollectorScannerWorker
	CollectorSecurityAlert             = sdkscope.CollectorSecurityAlert
	CollectorSemanticExtraction        = sdkscope.CollectorSemanticExtraction
	CollectorTempo                     = sdkscope.CollectorTempo
	CollectorTerraformState            = sdkscope.CollectorTerraformState
	CollectorVaultLive                 = sdkscope.CollectorVaultLive
	CollectorVulnerabilityIntelligence = sdkscope.CollectorVulnerabilityIntelligence
	CollectorWebhook                   = sdkscope.CollectorWebhook
)

// Variables and functions aliasing sdkscope for core callers.
var (
	AllCollectorKinds = sdkscope.AllCollectorKinds
)
