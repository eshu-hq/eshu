// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

// iacDriftToolIntents curates router intents for the runtime drift, IaC
// management, replatforming, cloud inventory, correlation, and evidence-packet
// tools. Families are named in annotations_intents_families.go.
func iacDriftToolIntents() map[string]toolIntent {
	return map[string]toolIntent{
		// runtime-drift
		"list_cloud_runtime_drift_findings": canonicalIntents("cloud runtime drift", "drift between cloud and terraform", "aws gcp azure drift findings", "resources that drifted from code", "multi cloud drift list"),
		"list_aws_runtime_drift_findings":   intents("aws runtime drift", "aws drift reducer findings", "aws drift rejected promotions", "aws account drift"),
		"export_cloud_runtime_drift_packet": intents("export drift evidence packet", "runtime drift investigation packet", "shareable drift report", "drift packet artifact"),
		// host-exposure-triage
		"list_toxic_exposure_combinations": canonicalIntents("toxic exposure combinations", "ec2 internet exposed imds wildcard findings", "host security risk findings", "toxic combination attack paths"),
		"list_security_group_rules":        intents("security group rules", "publicly exposed security group ports", "ingress egress rules by port", "security groups open to the internet"),
		"investigate_host_blast_radius":    intents("host blast radius dossier", "ec2 host security triage", "iam escalation and lateral reachability for instance", "forensic log locations for ec2 host"),
		// fleet-compute-posture
		"count_compute_posture": canonicalIntents("count compute posture", "fleet os eol counts", "how many instances run end of life os", "patchability breakdown fix available", "compute vulnerability posture rollup"),
		"list_compute_posture":  intents("list compute posture", "per resource ec2 ecr vulnerability posture", "compute resources with public exploit and fix available", "end of life ec2 hosts"),
		// security-remediation-progress
		"get_security_remediation_progress": intents("security remediation progress", "longitudinal vulnerability diff baseline vs current", "jira remediation ticket verification verdicts", "scan lapse unverified closures", "unticketed critical exposures"),
		// trusted-advisor
		"count_trusted_advisor_checks":   canonicalIntents("count trusted advisor checks", "aws trusted advisor summary by status service account", "how many trusted advisor error warning checks"),
		"list_trusted_advisor_checks":    intents("list trusted advisor checks", "aws trusted advisor recommendations", "trusted advisor security checks"),
		"list_trusted_advisor_resources": intents("list trusted advisor flagged resources", "resources flagged by trusted advisor check", "trusted advisor affected resources"),
		// terraform config vs state drift (not in a family)
		"list_terraform_config_state_drift_findings": intents("terraform config vs state drift", "state snapshot drift", "terraform address drift", "config state mismatch"),
		"list_terraform_providers":                   intents("terraform providers versions", "which repos use aws provider below 5", "terraform provider lockfile skew", "applied state terraform providers"),
		"list_terraform_modules":                     intents("terraform modules versions", "which repos consume terraform module", "internal terraform modules", "terragrunt module sources"),
		// iac-management
		"find_unmanaged_resources":       canonicalIntents("unmanaged aws resources", "resources not in terraform", "click ops resources", "cloud resources without iac owner", "image version drift"),
		"find_unmanaged_resource_owners": intents("who owns unmanaged resource", "owner candidates for drifted resource", "ownership packet for unmanaged resource", "which repo should manage resource"),
		"get_iac_management_status":      intents("is this resource managed by terraform", "iac management status", "safety gate for resource", "management state of arn"),
		"explain_iac_management_status":  intents("terraform ownership proof for one resource", "why is resource unmanaged", "evidence for management state", "terraform vs cloud evidence for arn"),
		// replatforming
		"compose_replatforming_plan":    canonicalIntents("replatforming plan", "migration plan to terraform", "ordered migration waves", "plan to bring service under iac", "import ready and blocked items"),
		"get_replatforming_rollups":     intents("replatforming rollups", "readiness by account and environment", "import ready vs needs review counts", "migration progress summary"),
		"propose_terraform_import_plan": intents("terraform import plan", "generate terraform import blocks", "import candidates for unmanaged resources", "terraform import commands"),
		// cloud inventory (not in a family)
		"list_cloud_resource_inventory":     intents("cloud resource inventory", "multi cloud resource identities", "resources by management origin", "list cloud resources by provider"),
		"list_cloud_resources":              intents("list cloud resources", "list ec2 instances rds databases s3 buckets", "cloud fleet resources by type and region", "aws resources with attributes and iac ownership"),
		"count_cloud_resources":             intents("count cloud resources", "cloud resource summary by type account region", "how many ec2 rds s3 resources", "cloud resources grouped by management origin"),
		"list_cloud_resource_types":         intents("supported cloud resource types", "cloud resource type catalog by provider and service", "which ec2 s3 lambda types exist with counts", "cloud resource types with zero counts"),
		"list_cloud_resource_relationships": intents("cloud resource relationships", "security group ingress egress rules", "iam role permissions can perform", "cloud resource neighbors inbound outbound"),
		"list_iac_resources":                intents("list terraform resources and modules", "browse iac modules source and version", "list terraform state resources and backends", "iac resources by type provider module"),
		"list_dns_records":                  intents("dns records", "route53 hosted zone records", "multi cloud dns routing", "dns record target cloud resource"),
		"list_ssm_host_inventory":           intents("ssm host inventory", "instances by ssm inventory", "ssm managed instances with platform", "application inventory per host"),
		"count_ssm_host_inventory":          intents("count ssm host inventory", "ssm managed host os and eol counts", "count ssm hosts running eol os", "ssm host inventory summary by platform"),
		// correlations and ownership (not in a family)
		"list_service_catalog_correlations":        intents("service catalog ownership", "service owner from catalog", "catalog drift for service", "backstage descriptor correlation"),
		"list_codeowners_ownership":                intents("codeowners rules", "who owns this path", "effective owner of repository", "codeowners declarations"),
		"resolve_resource_owners":                  intents("resolve resource owners", "who owns these ecr repositories or lambdas", "batch map cloud resources to repositories and codeowners", "vulnerability finding resource owners"),
		"list_runtime_version_declarations":        intents("repositories declaring a runtime version", "which repos use node below 20", "end of life runtime declarations", "declared node python go versions", "pinned runtime versions across repositories"),
		"list_kubernetes_correlations":             intents("kubernetes workload ownership", "workloads in namespace", "which cluster runs image", "kubernetes drift correlation"),
		"list_kubernetes_resources":                intents("list live kubernetes objects", "pods on node", "live kubernetes resources in namespace", "what is running in the cluster"),
		"count_kubernetes_resources":               intents("count kubernetes objects by kind", "how many pods per namespace", "kubernetes inventory summary"),
		"get_kubernetes_topology":                  intents("kubernetes object topology", "what does this pod connect to", "service ingress and secrets for a workload"),
		"list_observability_coverage_correlations": intents("alarm and dashboard coverage", "is this service monitored", "missing observability coverage", "log and trace coverage gaps"),
		"list_observability_dashboards":            intents("list observability dashboards", "grafana dashboards for service", "dashboards monitoring workload or repo", "search dashboards by title"),
		"list_observability_rules":                 intents("list observability alert rules", "firing alerts for service", "prometheus and mimir recording rules", "alert rules paging pagerduty service"),
		"list_observability_signals":               intents("list observability log streams", "traced services and service graph edges", "prometheus scrape targets", "loki tempo telemetry signals"),
		"list_admission_decisions":                 intents("why was candidate rejected", "correlation admission decisions", "ambiguous or stale correlations", "admission state for anchor"),
		// relationship evidence (not in a family)
		"get_relationship_evidence": intents("relationship evidence by resolved id", "evidence behind relationship", "confidence basis for edge", "dereference evidence pointer"),
		"list_relationship_edges":   intents("list relationship edges by verb", "typed graph edges", "edges stamped by tool", "browse relationship edges"),
		// evidence packets (not in a family)
		"export_deployable_unit_packet":  intents("deployable unit evidence packet", "export deployable unit admission truth", "admission decisions packet", "deployable unit report"),
		"build_evidence_citation_packet": intents("citation packet from handles", "hydrate file handles into citations", "cite sources for answer", "evidence citations"),
		"derive_visualization_packet":    intents("chart service evidence visually", "derive diagram from answer", "visualization from evidence", "render answer as graph"),
		// incident (not in a family)
		"get_incident_context":     intents("incident context", "who is on call for service", "pagerduty routing for service", "what changed before incident", "incident evidence packet"),
		"list_incidents":           intents("list recent incidents", "triggered and acknowledged pagerduty incidents", "incidents for service or escalation policy", "search incidents by title or status"),
		"list_pagerduty_services":  intents("list pagerduty services", "pagerduty business and technical services", "services on escalation policy", "search pagerduty service inventory"),
		"list_escalation_policies": intents("list pagerduty escalation policies", "escalation policy for service", "who does this service escalate to", "pagerduty escalation chains"),
		"get_oncall_schedule":      intents("get on call schedule", "who is currently on call", "active on call responders for service", "pagerduty schedule rotation roster"),
		"list_work_item_evidence":  intents("jira work item evidence", "tickets for service", "work items by project", "issue evidence by key"),
		"list_work_items":          intents("list jira work items", "search jira tickets", "work items by epic or sprint", "issues linked to repository"),
		"get_work_item_detail":     intents("get jira work item detail", "inspect jira issue by key", "jira ticket links and subtasks", "work item hierarchy"),
		// supply-chain read models & parity tools (#12259)
		"list_container_images":                 intents("list container images", "oci container images in graph", "images by digest or tag"),
		"list_advisories":                       intents("list vulnerability advisories", "browse cve catalog", "kev advisories by severity or ecosystem"),
		"get_vulnerability_detail":              intents("get vulnerability detail", "cve or ghsa advisory evidence detail", "cvss epss kev details for cve"),
		"list_package_dependency_chains":        intents("package dependency chains for repository", "consumer to publisher dependency chain", "which repository publishes this package"),
		"list_dependencies":                     intents("list package dependencies", "forward and reverse package dependencies", "what depends on package"),
		"list_repository_manifest_dependencies": intents("declared manifest dependencies for repository", "package.json go.mod requirements dependencies", "manifest dependency ranges in repo"),
		"list_sbom_components":                  intents("list sbom components", "packages inside sbom by purl or license", "sbom inventory for image or repository"),
		"list_code_scanning_alerts":             intents("list code scanning alerts", "codeql static analysis alerts", "open code scanning findings for repository"),
		"list_secret_scanning_alerts":           intents("list secret scanning alerts", "metadata only secret scanning alerts", "leaked credential alerts for repository"),
		"list_ci_cd_runs":                       intents("list ci cd workflow runs", "github actions runs by branch or commit", "failed workflow runs for repository"),
		"list_ci_cd_deployments":                intents("list ci cd deployments", "recent deployments by environment", "production deployments for repository"),
	}
}
