// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"fmt"
	"slices"
	"strings"
)

// This file holds the flat, checked-in schema DDL tables consumed by schema.go.
// Keeping the data literals here keeps schema.go focused on the EnsureSchema
// orchestration and backend-dialect logic. Add new graph entity labels, indexes,
// and constraints to the appropriate table below.

// schemaConstraints lists uniqueness and node-key constraints that must exist
// before any graph writes occur. The order stays stable so schema diffs remain
// easy to audit across releases.
var schemaConstraints = []string{
	// Repository identity
	"CREATE CONSTRAINT repository_id IF NOT EXISTS FOR (r:Repository) REQUIRE r.id IS UNIQUE",
	"CREATE CONSTRAINT repository_path IF NOT EXISTS FOR (r:Repository) REQUIRE r.path IS UNIQUE",

	// File identity
	"CREATE CONSTRAINT path IF NOT EXISTS FOR (f:File) REQUIRE f.path IS UNIQUE",

	// Directory identity
	"CREATE CONSTRAINT directory_path IF NOT EXISTS FOR (d:Directory) REQUIRE d.path IS UNIQUE",

	// Evidence story identity
	"CREATE CONSTRAINT evidence_artifact_id IF NOT EXISTS FOR (a:EvidenceArtifact) REQUIRE a.id IS UNIQUE",
	"CREATE CONSTRAINT environment_name IF NOT EXISTS FOR (e:Environment) REQUIRE e.name IS UNIQUE",

	// Code entity node-key constraints
	"CREATE CONSTRAINT function_unique IF NOT EXISTS FOR (f:Function) REQUIRE (f.name, f.path, f.line_number) IS UNIQUE",
	"CREATE CONSTRAINT class_unique IF NOT EXISTS FOR (c:Class) REQUIRE (c.name, c.path, c.line_number) IS UNIQUE",
	"CREATE CONSTRAINT trait_unique IF NOT EXISTS FOR (t:Trait) REQUIRE (t.name, t.path, t.line_number) IS UNIQUE",
	"CREATE CONSTRAINT interface_unique IF NOT EXISTS FOR (i:Interface) REQUIRE (i.name, i.path, i.line_number) IS UNIQUE",
	"CREATE CONSTRAINT macro_unique IF NOT EXISTS FOR (m:Macro) REQUIRE (m.name, m.path, m.line_number) IS UNIQUE",
	"CREATE CONSTRAINT variable_unique IF NOT EXISTS FOR (v:Variable) REQUIRE (v.name, v.path, v.line_number) IS UNIQUE",
	// Module carries two identities on one label. The canonical import-graph
	// path MERGEs on import_key (name + "@" + lang, globally shared across
	// repositories) while the semantic entity path MERGEs on uid (per-repo).
	// A name or (name, lang) uniqueness constraint fails on the semantic
	// nodes, which carry both properties and may share them (repos share
	// module names like "consts" or "index"). Semantic nodes carry no
	// import_key, so module_import_key constrains only canonical nodes.
	//
	// module_import_key is what makes the concurrent canonical MERGE safe
	// (#8168): without it two writers MERGEing the same key at once each
	// create a node, measured at 99 of 100 iterations on Neo4j. A populated
	// Neo4j graph needs its existing canonical duplicates collapsed and its
	// nodes keyed before writers start; bootstrap-data-plane runs that migration.
	"CREATE CONSTRAINT module_import_key IF NOT EXISTS FOR (m:Module) REQUIRE m.import_key IS UNIQUE",
	// module_name_lookup serves name reads (code import queries, the orphan
	// sweep's (name, lang) key, conformance reads; see the (#4594) module
	// identity record: identity is (name, language)).
	"CREATE INDEX module_name_lookup IF NOT EXISTS FOR (m:Module) ON (m.name)",
	"CREATE CONSTRAINT struct_cpp IF NOT EXISTS FOR (cstruct: Struct) REQUIRE (cstruct.name, cstruct.path, cstruct.line_number) IS UNIQUE",
	"CREATE CONSTRAINT enum_cpp IF NOT EXISTS FOR (cenum: Enum) REQUIRE (cenum.name, cenum.path, cenum.line_number) IS UNIQUE",
	"CREATE CONSTRAINT union_cpp IF NOT EXISTS FOR (cunion: Union) REQUIRE (cunion.name, cunion.path, cunion.line_number) IS UNIQUE",
	"CREATE CONSTRAINT annotation_unique IF NOT EXISTS FOR (a:Annotation) REQUIRE (a.name, a.path, a.line_number) IS UNIQUE",
	"CREATE CONSTRAINT record_unique IF NOT EXISTS FOR (r:Record) REQUIRE (r.name, r.path, r.line_number) IS UNIQUE",
	"CREATE CONSTRAINT property_unique IF NOT EXISTS FOR (p:Property) REQUIRE (p.name, p.path, p.line_number) IS UNIQUE",

	// Infrastructure entity constraints
	"CREATE CONSTRAINT k8s_resource_unique IF NOT EXISTS FOR (k:K8sResource) REQUIRE (k.name, k.kind, k.path, k.line_number) IS UNIQUE",
	"CREATE CONSTRAINT argocd_app_unique IF NOT EXISTS FOR (a:ArgoCDApplication) REQUIRE (a.name, a.path, a.line_number) IS UNIQUE",
	"CREATE CONSTRAINT argocd_appset_unique IF NOT EXISTS FOR (a:ArgoCDApplicationSet) REQUIRE (a.name, a.path, a.line_number) IS UNIQUE",
	"CREATE CONSTRAINT atlantis_project_unique IF NOT EXISTS FOR (p:AtlantisProject) REQUIRE (p.name, p.path, p.line_number) IS UNIQUE",
	"CREATE CONSTRAINT atlantis_workflow_unique IF NOT EXISTS FOR (w:AtlantisWorkflow) REQUIRE (w.name, w.path, w.line_number) IS UNIQUE",
	"CREATE CONSTRAINT gitlab_pipeline_unique IF NOT EXISTS FOR (p:GitlabPipeline) REQUIRE (p.name, p.path, p.line_number) IS UNIQUE",
	"CREATE CONSTRAINT gitlab_job_unique IF NOT EXISTS FOR (j:GitlabJob) REQUIRE (j.name, j.path, j.line_number) IS UNIQUE",
	"CREATE CONSTRAINT xrd_unique IF NOT EXISTS FOR (x:CrossplaneXRD) REQUIRE (x.name, x.path, x.line_number) IS UNIQUE",
	"CREATE CONSTRAINT composition_unique IF NOT EXISTS FOR (c:CrossplaneComposition) REQUIRE (c.name, c.path, c.line_number) IS UNIQUE",
	"CREATE CONSTRAINT claim_unique IF NOT EXISTS FOR (cl:CrossplaneClaim) REQUIRE (cl.name, cl.kind, cl.path, cl.line_number) IS UNIQUE",
	"CREATE CONSTRAINT kustomize_unique IF NOT EXISTS FOR (ko:KustomizeOverlay) REQUIRE ko.path IS UNIQUE",
	"CREATE CONSTRAINT helm_chart_unique IF NOT EXISTS FOR (h:HelmChart) REQUIRE (h.name, h.path) IS UNIQUE",
	"CREATE CONSTRAINT helm_values_unique IF NOT EXISTS FOR (hv:HelmValues) REQUIRE hv.path IS UNIQUE",
	"CREATE CONSTRAINT helm_value_definition_unique IF NOT EXISTS FOR (hvd:HelmValueDefinition) REQUIRE (hvd.name, hvd.path, hvd.line_number) IS UNIQUE",
	"CREATE CONSTRAINT helm_template_value_usage_unique IF NOT EXISTS FOR (htvu:HelmTemplateValueUsage) REQUIRE (htvu.name, htvu.path, htvu.line_number) IS UNIQUE",

	// Terraform entity constraints. TerraformResource is config-declared only
	// as of #5443 (state-observed resources now MERGE under
	// TerraformStateResource, uid-constrained only — see uidConstraintLabels
	// below); this composite constraint's (name, path, line_number) shape is
	// meaningful again because every row now has a real file path and line.
	"CREATE CONSTRAINT tf_resource_unique IF NOT EXISTS FOR (r:TerraformResource) REQUIRE (r.name, r.path, r.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_variable_unique IF NOT EXISTS FOR (v:TerraformVariable) REQUIRE (v.name, v.path, v.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_output_unique IF NOT EXISTS FOR (o:TerraformOutput) REQUIRE (o.name, o.path, o.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_module_unique IF NOT EXISTS FOR (m:TerraformModule) REQUIRE (m.name, m.path) IS UNIQUE",
	"CREATE CONSTRAINT tf_datasource_unique IF NOT EXISTS FOR (ds:TerraformDataSource) REQUIRE (ds.name, ds.path, ds.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_provider_unique IF NOT EXISTS FOR (p:TerraformProvider) REQUIRE (p.name, p.path, p.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_local_unique IF NOT EXISTS FOR (l:TerraformLocal) REQUIRE (l.name, l.path, l.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_backend_unique IF NOT EXISTS FOR (b:TerraformBackend) REQUIRE (b.name, b.path, b.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_import_unique IF NOT EXISTS FOR (i:TerraformImport) REQUIRE (i.name, i.path, i.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_moved_unique IF NOT EXISTS FOR (m:TerraformMovedBlock) REQUIRE (m.name, m.path, m.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_removed_unique IF NOT EXISTS FOR (r:TerraformRemovedBlock) REQUIRE (r.name, r.path, r.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_check_unique IF NOT EXISTS FOR (c:TerraformCheck) REQUIRE (c.name, c.path, c.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tf_lock_provider_unique IF NOT EXISTS FOR (p:TerraformLockProvider) REQUIRE (p.name, p.path, p.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tg_config_unique IF NOT EXISTS FOR (tg:TerragruntConfig) REQUIRE tg.path IS UNIQUE",
	"CREATE CONSTRAINT tg_dependency_unique IF NOT EXISTS FOR (td:TerragruntDependency) REQUIRE (td.name, td.path, td.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tg_input_unique IF NOT EXISTS FOR (ti:TerragruntInput) REQUIRE (ti.name, ti.path, ti.line_number) IS UNIQUE",
	"CREATE CONSTRAINT tg_local_unique IF NOT EXISTS FOR (tl:TerragruntLocal) REQUIRE (tl.name, tl.path, tl.line_number) IS UNIQUE",

	// Type annotation constraint
	"CREATE CONSTRAINT type_annotation_unique IF NOT EXISTS FOR (ta:TypeAnnotation) REQUIRE (ta.name, ta.path, ta.line_number) IS UNIQUE",

	// CloudFormation entity constraints
	"CREATE CONSTRAINT cf_resource_unique IF NOT EXISTS FOR (r:CloudFormationResource) REQUIRE (r.name, r.path, r.line_number) IS UNIQUE",
	"CREATE CONSTRAINT cf_parameter_unique IF NOT EXISTS FOR (p:CloudFormationParameter) REQUIRE (p.name, p.path, p.line_number) IS UNIQUE",
	"CREATE CONSTRAINT cf_output_unique IF NOT EXISTS FOR (o:CloudFormationOutput) REQUIRE (o.name, o.path, o.line_number) IS UNIQUE",

	// Ecosystem / workload constraints
	"CREATE CONSTRAINT ecosystem_name IF NOT EXISTS FOR (e:Ecosystem) REQUIRE e.name IS UNIQUE",
	"CREATE CONSTRAINT tier_name IF NOT EXISTS FOR (t:Tier) REQUIRE t.name IS UNIQUE",
	"CREATE CONSTRAINT workload_id IF NOT EXISTS FOR (w:Workload) REQUIRE w.id IS UNIQUE",
	"CREATE CONSTRAINT workload_instance_id IF NOT EXISTS FOR (i:WorkloadInstance) REQUIRE i.id IS UNIQUE",
	"CREATE CONSTRAINT endpoint_id IF NOT EXISTS FOR (e:Endpoint) REQUIRE e.id IS UNIQUE",

	// Advisory group identity — the thin anchor for alias-connected advisory
	// groups projected from canonical winners (#10411). Keyed by the 3.2 group
	// id so the reconcile MERGE is a unique seek, never an AdvisoryGroup scan.
	"CREATE CONSTRAINT advisory_group_id IF NOT EXISTS FOR (g:AdvisoryGroup) REQUIRE g.id IS UNIQUE",

	// Supply-chain graph node identities (#12258). Each node is MERGEd on id
	// alone, so the reconcile is a unique seek, never a label scan.
	"CREATE CONSTRAINT sbom_document_id IF NOT EXISTS FOR (d:SBOMDocument) REQUIRE d.id IS UNIQUE",
	"CREATE CONSTRAINT attestation_id IF NOT EXISTS FOR (a:Attestation) REQUIRE a.id IS UNIQUE",
	"CREATE CONSTRAINT ci_run_id IF NOT EXISTS FOR (r:CIRun) REQUIRE r.id IS UNIQUE",
	"CREATE CONSTRAINT ci_deployment_id IF NOT EXISTS FOR (d:CIDeployment) REQUIRE d.id IS UNIQUE",
	"CREATE CONSTRAINT security_alert_id IF NOT EXISTS FOR (a:SecurityAlert) REQUIRE a.id IS UNIQUE",
	// Repository-anchored supply-chain nodes carry the owning repository in
	// repository_id. Repository retirement's G5w cascade and its 2z residue
	// census seek these indexes (storage/cypher/retirement_retract.go), so
	// neither scans the label.
	"CREATE INDEX ci_run_repository_id IF NOT EXISTS FOR (r:CIRun) ON (r.repository_id)",
	"CREATE INDEX ci_deployment_repository_id IF NOT EXISTS FOR (d:CIDeployment) ON (d.repository_id)",
	"CREATE INDEX security_alert_repository_id IF NOT EXISTS FOR (a:SecurityAlert) ON (a.repository_id)",
	// Work item graph anchors (#12263). CHILD_OF, BLOCKS, and RELATES_TO
	// name their WorkItem target by work_item_key; the parent's inbound
	// CHILD_OF reconcile seeks children by parent_key; repository
	// retirement's G5s cascade and its 2z census seek a tombstone scope's
	// WorkItems by scope_id (storage/cypher/retractable_node_labels.go). Each
	// is a NodeIndexSeek, never a WorkItem label scan.
	"CREATE INDEX work_item_key IF NOT EXISTS FOR (w:WorkItem) ON (w.work_item_key)",
	"CREATE INDEX work_item_parent_key IF NOT EXISTS FOR (w:WorkItem) ON (w.parent_key)",
	"CREATE INDEX work_item_scope_id IF NOT EXISTS FOR (w:WorkItem) ON (w.scope_id)",
	// Documentation document graph anchors (#12263). The AlertRule
	// DOCUMENTED_IN bridge seeks AlertRules by runbook_url and counts
	// documents sharing a source_url; the complete-generation sweep seeks a
	// scope's documents by scope_id.
	"CREATE INDEX documentation_document_source_url IF NOT EXISTS FOR (d:DocumentationDocument) ON (d.source_url)",
	"CREATE INDEX documentation_document_scope_id IF NOT EXISTS FOR (d:DocumentationDocument) ON (d.scope_id)",
	"CREATE INDEX alert_rule_runbook_url IF NOT EXISTS FOR (a:AlertRule) ON (a.runbook_url)",

	// Cloud action identity — the closed-catalog action a Function invokes via an
	// AWS SDK call (#2723). Keyed by id so the inline INVOKES_CLOUD_ACTION MERGE
	// is an O(1) lookup rather than a CloudAction label scan per row.
	"CREATE CONSTRAINT cloud_action_id IF NOT EXISTS FOR (a:CloudAction) REQUIRE a.id IS UNIQUE",

	// Codeowners team identity — the owner token a CODEOWNERS rule names
	// verbatim (issue #5419 Phase 3). Keyed by ref so the inline
	// DECLARES_CODEOWNER MERGE is an O(1) lookup rather than a CodeownerTeam
	// label scan per row.
	"CREATE CONSTRAINT codeowner_team_ref IF NOT EXISTS FOR (t:CodeownerTeam) REQUIRE t.ref IS UNIQUE",

	// Runtime declaration identity — one declared runtime version per (repo,
	// file, line, runtime, token position), the graph key the #8815 arbiter
	// ruling fixed for runtime_declaration.version (#8816). Composite so the
	// reducer MERGE is a unique-index seek on Neo4j (MergeUniqueNode in the
	// PROFILE recorded in (#8816)).
	"CREATE CONSTRAINT runtime_declaration_identity IF NOT EXISTS FOR (d:RuntimeDeclaration) REQUIRE (d.repo_id, d.relative_path, d.line_number, d.runtime, d.order_index) IS UNIQUE",

	// Platform identity
	"CREATE CONSTRAINT platform_id IF NOT EXISTS FOR (p:Platform) REQUIRE p.id IS UNIQUE",

	// Source-local projection record identity — required for MERGE performance.
	// Without this constraint, MERGE on SourceLocalRecord does a full label scan
	// per row, turning large-repo projection into O(n²).
	"CREATE CONSTRAINT source_local_record_unique IF NOT EXISTS FOR (n:SourceLocalRecord) REQUIRE (n.scope_id, n.generation_id, n.record_id) IS UNIQUE",

	// Parameter constraint
	"CREATE CONSTRAINT parameter_unique IF NOT EXISTS FOR (p:Parameter) REQUIRE (p.name, p.path, p.function_line_number) IS UNIQUE",
}

// uidConstraintLabels lists entity labels that receive a uid uniqueness
// constraint. The set is maintained here as part of the Go-owned graph schema.
var uidConstraintLabels = []string{
	// AlertRule backs the uid MERGE for Grafana/Mimir alert rules (#12236).
	"AlertRule",
	"AnalyticsModel",
	"Annotation",
	"ArgoCDApplication",
	"ArgoCDApplicationSet",
	"AtlantisProject",
	"AtlantisWorkflow",
	"CidrBlock",
	"Class",
	"CloudResource",
	// CloudSecurityFinding backs the uid uniqueness constraint on normalized
	// cloud security, posture, vulnerability, and health finding nodes (#12405).
	"CloudSecurityFinding",
	// CloudFormation extended entities (#5954). Registered here rather than as
	// composite (name, path, line_number) constraints in schemaConstraints: the
	// projector MERGEs these by uid rather than by a composite key, so the uid
	// constraint is the uniqueness guarantee these labels rely on.
	"CloudFormationCondition",
	"CloudFormationExport",
	"CloudFormationImport",
	"CloudFormationOutput",
	"CloudFormationParameter",
	"CloudFormationResource",
	"CodeTaintEvidence",
	"ContainerImage",
	"ContainerImageDescriptor",
	"ContainerImageIndex",
	"ContainerImageTagObservation",
	"CrossplaneClaim",
	"CrossplaneComposition",
	"CrossplaneXRD",
	"DashboardAsset",
	"DNSRecord",
	"DockerfileInstall",
	"DataAsset",
	"DataColumn",
	"DataContract",
	"DataOwner",
	"DataQualityCheck",
	// DocumentationDocument and DocumentationSection back the uid MERGE in
	// canonical/node/documentation_edges.go (#12263). DocumentationSection
	// carried only the Neo4j-only #7057 documentation_section_uid RANGE index
	// before; the uniqueness constraint replaces it on Neo4j and gives
	// the graph backend a seek for the same MERGE.
	"DocumentationDocument",
	"DocumentationSection",
	"Enum",
	// EscalationPolicy backs the uid MERGE for live PagerDuty escalation
	// policies (#12236 observability/PagerDuty topology).
	"EscalationPolicy",
	"ExternalPrincipal",
	"File",
	"FluxBucket",
	"FluxGitRepository",
	"FluxHelmRelease",
	"FluxHelmRepository",
	"FluxKustomization",
	"FluxOCIRepository",
	"Function",
	"GitlabJob",
	"GitlabPipeline",
	// GrafanaDashboard backs the uid MERGE for live Grafana dashboards (#12236).
	"GrafanaDashboard",
	"HelmChart",
	"HelmValues",
	"HelmValueDefinition",
	"HelmTemplateValueUsage",
	// IAMWildcardScope backs the uid uniqueness constraint on broad/wildcard IAM
	// permission scope nodes (#12305).
	"IAMWildcardScope",
	"ImplBlock",
	// Incident backs the uid MERGE for provider incident records (#12236).
	"Incident",
	"IncidentRoutingEvidence",
	"Interface",
	"K8sResource",
	// KubernetesNamespace backs the uid MERGE in
	// kubernetes/namespace.go (issue #5651): before this constraint
	// existed, MERGE (n:KubernetesNamespace {uid: row.uid}) fell back to an
	// unindexed KubernetesNamespace label scan on every reducer write. See the
	// kubernetes_namespace_cluster_id / kubernetes_namespace_namespace read
	// indexes in schema_tables_indexes.go for the sibling read-path fix.
	"KubernetesNamespace",
	// The #12231 live topology labels back the kubernetes/topology writer's
	// uid MERGE and its MATCH-MATCH-MERGE edge endpoints.
	"KubernetesCrossplaneResource",
	"KubernetesExternalSecret",
	"KubernetesGatewayRoute",
	"KubernetesGitOpsApplication",
	"KubernetesIngress",
	"KubernetesNode",
	"KubernetesPVC",
	"KubernetesSecret",
	"KubernetesService",
	"KubernetesWorkload",
	"KustomizeOverlay",
	// LokiLogStream backs the uid MERGE for live Loki log streams (#12236).
	"LokiLogStream",
	"Macro",
	"Module",
	// ObservabilitySource backs the uid MERGE for Grafana datasources and
	// other observability source instances (#12236).
	"ObservabilitySource",
	// OnCallSchedule backs the uid MERGE for PagerDuty schedules (#12236).
	"OnCallSchedule",
	"PagerDutyDeclaration",
	// PagerDutyService backs the uid MERGE for live PagerDuty services (#12236).
	"PagerDutyService",
	"Package",
	"PackageArtifact",
	"PackageDependency",
	"PackageRegistryPackageArtifact",
	"PackageRegistryPackageDependency",
	"PackageRegistryPackage",
	"PackageRegistryPackageVersion",
	"PackageRegistryRegistryEvent",
	"PackageVersion",
	"PrefixList",
	"Property",
	"Protocol",
	"ProtocolImplementation",
	"QueryExecution",
	"Record",
	// RegistryEvent/PackageRegistryRegistryEvent back one source-reported
	// package_registry.registry_event fact (#5458): a publish/yank/unyank/
	// deprecate/delete/unlist lifecycle record scoped to a PackageVersion, the
	// per-version timeline the epic names.
	"RegistryEvent",
	// ResourceVulnerabilityPosture backs the uid uniqueness constraint on
	// per-resource vulnerability scan posture nodes (#12455).
	"ResourceVulnerabilityPosture",
	// SSM host inventory observation labels (eshu-hq/eshu#9558): MERGEd by
	// stable uid, so each backend seeks the uid constraint below instead of
	// scanning the label per row.
	"SSMHostApplication",
	"SSMHostPlatform",
	"SecretsIAMSecretMetadataPath",
	"SecretsIAMServiceAccount",
	"SecretsIAMVaultAuthRole",
	"SecretsIAMVaultPolicy",
	"SecurityGroupRule",
	"ShellCommand",
	"SqlColumn",
	"SqlFunction",
	"SqlIndex",
	"SqlMigration",
	"SqlTable",
	"SqlTrigger",
	"SqlView",
	"Struct",
	"TerraformDataSource",
	"TerraformBackend",
	"TerraformCheck",
	"TerraformImport",
	"TerraformLockProvider",
	"TerraformLocal",
	"TerraformModule",
	"TerraformMovedBlock",
	"TerraformOutput",
	"TerraformProvider",
	"TerraformRemovedBlock",
	"TerraformResource",
	// TerraformStateResource is the state-side sibling of TerraformResource
	// (#5443). Before this split, both config-declared and Terraform-state-
	// observed resources shared the TerraformResource label; the state-side
	// canonical writer (tfstate_canonical_writer.go) now MERGEs its own label
	// so config-declared and state-applied resources are distinguishable by
	// label alone, with zero heuristics. Only a uid uniqueness constraint is
	// registered here (see schema_tables.go's Terraform entity constraints
	// comment for why the composite (name, path, line_number) shape does not
	// carry over: state rows use a synthetic tfstate:// path and a hardcoded
	// line_number of 1, so uid — already a collision-resistant sha256 over
	// kind/scope/lineage/address — is state resources' only meaningful
	// identity key).
	// TempoService backs the uid MERGE for traced runtime services (#12236).
	"TempoService",
	"TerraformBlock",
	"TerraformStateResource",
	"TerraformVariable",
	"TerragruntConfig",
	// TrustedAdvisorCheck backs the uid uniqueness constraint on deduplicated
	// Trusted Advisor check/recommendation nodes (#12455).
	"TrustedAdvisorCheck",
	"TerragruntDependency",
	"TerragruntInput",
	"TerragruntLocal",
	// ToxicCombinationFinding backs the uid uniqueness constraint on Phase 3
	// compound host risk finding nodes (#12306).
	"ToxicCombinationFinding",
	"TypeAlias",
	"TypeAnnotation",
	"Typedef",
	"Trait",
	"Union",
	"Variable",
	// WorkItem backs the uid MERGE for Jira work items projected from winning
	// work_items_current rows (#12263, storage/cypher/edge/writer/workitem).
	"WorkItem",
	"Component",
	"OciImageDescriptor",
	"OciImageIndex",
	"OciImageManifest",
	"OciImageReferrer",
	"OciImageTagObservation",
	"OciRegistryRepository",
}

// uidConstrainedLabelSet indexes uidConstraintLabels for
// HasUIDUniquenessConstraint.
var uidConstrainedLabelSet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(uidConstraintLabels))
	for _, label := range uidConstraintLabels {
		set[label] = struct{}{}
	}
	return set
}()

// HasUIDUniquenessConstraint reports whether the graph schema gives label a
// <label>_uid_unique uniqueness constraint. The constraint is applied on every
// backend, so on Neo4j a `MATCH (n:<label>) WHERE n.uid = $x` read plans as a
// unique index seek instead of a label scan. Query handlers use it to decide
// which by-id reads can anchor on uid (issue #7089). The label match is exact
// and case-sensitive.
func HasUIDUniquenessConstraint(label string) bool {
	_, ok := uidConstrainedLabelSet[label]
	return ok
}

// UIDUniquenessConstrainedLabels returns every label HasUIDUniquenessConstraint
// reports true for, sorted, as a fresh slice the caller may modify. The Neo4j
// entity-context anchor seeks each of them on uid (issue #7212), so a label
// added to uidConstraintLabels joins that anchor with no hand-listed change.
func UIDUniquenessConstrainedLabels() []string {
	return sortedLabels(uidConstrainedLabelSet)
}

// registeredLabelIdentityKeyGroups maps every schema-registered node label
// (from uidConstraintLabels, CREATE CONSTRAINT statements in
// schemaConstraints, and CREATE INDEX statements in neo4jUIDLookupIndexes) to
// its distinct uniqueness/node-key or uid-lookup identity key groups. Labels
// in uidConstraintLabels place ["uid"] first, followed by any additional
// constraint or uid-lookup key groups in DDL order.
var registeredLabelIdentityKeyGroups = func() map[string][][]string {
	groupsByLabel := make(map[string][][]string, len(uidConstraintLabels)+len(schemaConstraints)+len(neo4jUIDLookupIndexes))
	for _, label := range uidConstraintLabels {
		groupsByLabel[label] = [][]string{{"uid"}}
	}
	addStatementGroup := func(stmt string) {
		parsed, err := parseSchemaIndexKey(stmt)
		if err != nil {
			panic(fmt.Sprintf("graph: parse schema identity statement %q: %v", stmt, err))
		}
		if parsed.IsRelationship || len(parsed.Properties) == 0 {
			return
		}
		group := slices.Clone(parsed.Properties)
		existing := groupsByLabel[parsed.Label]
		for _, g := range existing {
			if slices.Equal(g, group) {
				return
			}
		}
		groupsByLabel[parsed.Label] = append(existing, group)
	}
	for _, stmt := range schemaConstraints {
		if !strings.HasPrefix(stmt, "CREATE CONSTRAINT ") {
			continue
		}
		addStatementGroup(stmt)
	}
	for _, stmt := range neo4jUIDLookupIndexes {
		if !strings.HasPrefix(stmt, "CREATE INDEX ") {
			continue
		}
		addStatementGroup(stmt)
	}
	return groupsByLabel
}()

// registeredLabelIdentityKeys maps every schema-registered node label to the
// sorted union of properties participating in any uniqueness/node-key
// constraint or uid lookup index on that label.
var registeredLabelIdentityKeys = func() map[string][]string {
	keysByLabel := make(map[string][]string, len(registeredLabelIdentityKeyGroups))
	for label, groups := range registeredLabelIdentityKeyGroups {
		var union []string
		for _, group := range groups {
			for _, prop := range group {
				if !slices.Contains(union, prop) {
					union = append(union, prop)
				}
			}
		}
		slices.Sort(union)
		keysByLabel[label] = union
	}
	return keysByLabel
}()

// IsRegisteredLabel reports whether label is a registered node label in the
// graph schema (covered by uidConstraintLabels, a CREATE CONSTRAINT entry in
// schemaConstraints, or a CREATE INDEX entry in neo4jUIDLookupIndexes). The
// match is exact and case-sensitive.
func IsRegisteredLabel(label string) bool {
	_, ok := registeredLabelIdentityKeyGroups[label]
	return ok
}

// IdentityKeyGroupsForLabel returns the distinct uniqueness/node-key and
// uid-lookup identity key groups declared for label in uidConstraintLabels,
// schemaConstraints, and neo4jUIDLookupIndexes (in DDL order, with ["uid"]
// first when label is in uidConstraintLabels), as a fresh defensive copy whose
// outer and inner slices callers may mutate safely. Returns (nil, false) for
// unregistered labels.
//
// MERGE callers must validate their chosen identity key set against one
// complete group returned here so MERGE always matches an active uniqueness
// constraint, node-key constraint, or uid lookup index rather than a partial
// subset or cross-group combination.
func IdentityKeyGroupsForLabel(label string) ([][]string, bool) {
	groups, ok := registeredLabelIdentityKeyGroups[label]
	if !ok {
		return nil, false
	}
	out := make([][]string, len(groups))
	for i, group := range groups {
		out[i] = slices.Clone(group)
	}
	return out, true
}

// IdentityKeysForLabel returns the sorted union of properties participating in
// any uniqueness/node-key constraint or uid lookup index on label (from
// uidConstraintLabels, schemaConstraints, and neo4jUIDLookupIndexes), as a
// fresh defensive copy that callers may mutate safely. Returns (nil, false)
// for unregistered labels.
//
// For MERGE identity validation, call IdentityKeyGroupsForLabel instead so
// callers match one complete identity key group rather than an arbitrary
// subset or cross-group combination of keys.
func IdentityKeysForLabel(label string) ([]string, bool) {
	keys, ok := registeredLabelIdentityKeys[label]
	if !ok {
		return nil, false
	}
	return slices.Clone(keys), true
}

// RegisteredLabels returns every label IsRegisteredLabel reports true for,
// sorted in ascending order, as a fresh defensive copy.
func RegisteredLabels() []string {
	labels := make([]string, 0, len(registeredLabelIdentityKeyGroups))
	for label := range registeredLabelIdentityKeyGroups {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	return labels
}
