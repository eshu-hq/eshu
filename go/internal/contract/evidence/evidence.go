// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

const (
	// EvidenceSourceWorkloads identifies workload finalization evidence.
	EvidenceSourceWorkloads = "finalization/workloads"
	// EvidenceSourceDocument stamps DocumentationDocument nodes.
	EvidenceSourceDocument = "reducer/documentation-document"
	// EvidenceSourceAlertRule stamps the AlertRule DOCUMENTED_IN bridge.
	EvidenceSourceAlertRule = "reducer/documentation-alert-rule"
	// EvidenceSourceWorkItem stamps documentation work-item bridges.
	EvidenceSourceWorkItem = "reducer/documentation-work-item"
	// EvidenceSourceTracking is the TRACKED_BY bridge evidence source.
	EvidenceSourceTracking = "reducer/incident-work-item-tracking"
	// WorkItemEvidenceSource is the work-item graph evidence source.
	WorkItemEvidenceSource = "reducer/work-item-graph"
	// IncidentEvidenceSource is the incident finding evidence source.
	IncidentEvidenceSource = "reducer/incident-security-finding"
	// CrossRepoEvidenceSource is the cross-repo resolver evidence source.
	CrossRepoEvidenceSource = "resolver/cross-repo"
	// KubernetesNamespaceEvidenceSource is the k8s namespace evidence source.
	KubernetesNamespaceEvidenceSource = "reducer/kubernetes-namespaces"
)

// AWSRelationshipEvidenceSource returns the AWS relationship evidence source.
func AWSRelationshipEvidenceSource() string { return "reducer/aws-relationships" }

// GCPRelationshipEvidenceSource returns the GCP relationship evidence source.
func GCPRelationshipEvidenceSource() string { return "reducer/gcp-relationships" }

// AzureRelationshipEvidenceSource returns the Azure relationship evidence source.
func AzureRelationshipEvidenceSource() string { return "reducer/azure-relationships" }
