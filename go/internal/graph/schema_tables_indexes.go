// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

// This file holds the secondary-index and fulltext-index DDL tables split out
// of schema_tables.go to stay under the repo's 500-line file cap. Consumed by
// schema.go the same way schema_tables.go's constraint tables are; add new
// performance, NornicDB-only merge-lookup, or fulltext indexes here.

// schemaPerformanceIndexes lists secondary indexes that improve query
// performance for common access patterns.
var schemaPerformanceIndexes = []string{
	"CREATE INDEX function_lang IF NOT EXISTS FOR (f:Function) ON (f.lang)",
	// Function and inheritance edge retractions anchor cleanup by repo_id or
	// changed file path. Keep those cleanup passes index-backed on NornicDB
	// instead of scanning every code-entity label in large corpora.
	"CREATE INDEX function_repo_id IF NOT EXISTS FOR (f:Function) ON (f.repo_id)",
	"CREATE INDEX function_path IF NOT EXISTS FOR (f:Function) ON (f.path)",
	// The retirement G5f File retract (#8659) anchors on `(f:File)` by
	// `repo_id`, the same shape as the function retracts above. Declared
	// for both backends so the retract seeks on Neo4j and NornicDB alike:
	// live Neo4j EXPLAIN moved the statement from NodeByLabelScan to a
	// RANGE seek on this index. `f.repo_id` is immutable per node (a File
	// belongs to one repository for its whole life), so every write after
	// the first maintains the value already held.
	"CREATE INDEX file_repo_id IF NOT EXISTS FOR (f:File) ON (f.repo_id)",
	// The directory language-query route (#6541) seeks a granted repository's
	// directories by `(d:Directory {repo_id: rid})` instead of walking a
	// variable-length CONTAINS chain to a Repository node. On the pinned
	// NornicDB build an inline property inside a MATCH pattern is served by an
	// index seek while the identical predicate in a WHERE is not, so this
	// index is what makes that anchor a seek rather than a Directory label
	// scan: the same aggregation measured 53ms as a seek against 4.964s
	// through a WHERE at a grant of one repository. It is declared for both
	// backends because the query-plan gate profiles the statement on Neo4j,
	// where the anchor must plan as NodeIndexSeek.
	//
	// The write-side cost is real and is not zero: `d.repo_id` is written by
	// every Directory MERGE and SET the canonical projector emits
	// (node.DirectoryNodeCypher), so each of those now also maintains
	// this index entry, and a full projection writes one Directory per
	// directory per repository. The trade is taken on the measured read win:
	// the corpus run timed this statement at 15.987s with the index
	// absent against 8.534s with it present, at a grant of fifty repositories,
	// and with it absent the statement is slower unscoped (15.384s) than the
	// one it replaced (12.484s). repo_id being effectively immutable per node
	// -- a Directory belongs to one repository for its whole life, so every
	// write after the first writes the value the node already holds -- is a
	// secondary comfort, and only the immutability itself is established (#6541
	// verified d.repo_id == Repository.id, and that one Directory belongs to
	// one repository). Whether NornicDB charges a same-value SET less index
	// maintenance than a value-changing one is NOT verified: that is a claim
	// about the backend's index implementation with no measurement behind it,
	// which is why the trade is not rested on it. The projection-side delta at
	// corpus scale IS now measured, and it is a bound rather than a null: six
	// reps per arm, alternating absent/present so machine drift cannot land on
	// one arm, a fresh container and a fresh volume per rep, the arms differing
	// only in whether the one DDL statement containing `directory_repo_id` is
	// applied, over the same corpus recipe and the same backend image digest as
	// the read-side run (50 repositories / 20,000 directories / 200,000 files,
	// absolute_target_applicable: false). The directory-node phase -- the phase
	// that writes `d.repo_id` -- took a mean 1.525s (1.494-1.544s, stdev 0.017s)
	// with the index present against 1.537s (1.519-1.559s, stdev 0.018s) absent;
	// whole projection 49.422s against 49.442s. It does not resolve: the point
	// estimate is negative in four of the five measured phases and in the total
	// (only files, at +0.009s, is positive), so the honest figure is the
	// upper 95% CI limit read as a bound -- at most +10.3 ms across 20,000
	// Directory MERGE/SET rows, at most +0.52 µs per directory write, at most
	// +0.67% of the phase; whole projection at most +396 ms on 49.4s, at most
	// +0.80%. Resolving the directory-node delta would need ~33 reps per arm,
	// the whole-projection delta ~4,200. Per-batch time with the index present
	// is flat -- -1.1e-5 s/batch across 40 batches, so the 40th batch of 500
	// directories is no slower than the first with 19,500 entries already in the
	// index, total drift under 0.5 ms -- so maintenance is not degrading as the
	// index fills; the files phase's +3.4e-5 s/batch slope is identical to six
	// significant figures in both arms, which makes it the graph growing under
	// 200,000 File MERGEs rather than this index. What that bounded write cost
	// buys is the index-ABSENT to index-PRESENT step, not the BEFORE->AFTER
	// total of the rewrite: 4.5x at grant-1/50 (0.333s -> 0.074s), 1.6x at
	// grant-5/50 (1.498s -> 0.922s), 1.9x at grant-50/50 (15.987s -> 8.534s),
	// 2.1x unscoped/50 (15.384s -> 7.465s) and 2.0x unscoped/200 (15.446s ->
	// 7.603s) -- a read-side saving of roughly 0.26s to 7.9s depending on grant
	// width against a write-side bound of at most +396 ms on a 49.4s
	// projection. Unscoped the index is not an optimisation on top of the
	// rewrite but what brings the statement inside the 10s deadline at all
	// (absent DEADLINE_FAILED at 10.010s, present 8.325s with 50 rows). The
	// 15.722s -> 0.074s pair quoted for grant-1/50 elsewhere is the
	// rewrite-plus-index total against origin/main, not this index's share of
	// it. Full record:
	// (#6541). Read "the
	// index changes reads only" in the schema-compatibility note
	// (schema_application.go) as "it moves no MERGE or MATCH identity, so a
	// writer on the previous fingerprint writes the identical graph" -- which
	// is what that note is about -- and not as "it costs writes nothing".
	"CREATE INDEX directory_repo_id IF NOT EXISTS FOR (d:Directory) ON (d.repo_id)",
	"CREATE INDEX shell_command_repo_id IF NOT EXISTS FOR (s:ShellCommand) ON (s.repo_id)",
	"CREATE INDEX shell_command_path IF NOT EXISTS FOR (s:ShellCommand) ON (s.path)",
	"CREATE INDEX class_repo_id IF NOT EXISTS FOR (c:Class) ON (c.repo_id)",
	"CREATE INDEX class_path IF NOT EXISTS FOR (c:Class) ON (c.path)",
	"CREATE INDEX interface_repo_id IF NOT EXISTS FOR (i:Interface) ON (i.repo_id)",
	"CREATE INDEX interface_path IF NOT EXISTS FOR (i:Interface) ON (i.path)",
	"CREATE INDEX trait_repo_id IF NOT EXISTS FOR (t:Trait) ON (t.repo_id)",
	"CREATE INDEX trait_path IF NOT EXISTS FOR (t:Trait) ON (t.path)",
	"CREATE INDEX struct_repo_id IF NOT EXISTS FOR (s:Struct) ON (s.repo_id)",
	"CREATE INDEX struct_path IF NOT EXISTS FOR (s:Struct) ON (s.path)",
	"CREATE INDEX enum_repo_id IF NOT EXISTS FOR (e:Enum) ON (e.repo_id)",
	"CREATE INDEX enum_path IF NOT EXISTS FOR (e:Enum) ON (e.path)",
	"CREATE INDEX protocol_repo_id IF NOT EXISTS FOR (p:Protocol) ON (p.repo_id)",
	"CREATE INDEX protocol_path IF NOT EXISTS FOR (p:Protocol) ON (p.path)",
	"CREATE INDEX class_lang IF NOT EXISTS FOR (c:Class) ON (c.lang)",
	"CREATE INDEX annotation_lang IF NOT EXISTS FOR (a:Annotation) ON (a.lang)",
	"CREATE INDEX k8s_kind IF NOT EXISTS FOR (k:K8sResource) ON (k.kind)",
	"CREATE INDEX k8s_namespace IF NOT EXISTS FOR (k:K8sResource) ON (k.namespace)",
	// KustomizeOverlay repo_id index backs the #5445 EXTENDS_BASE resolver's
	// full-repo read (go/internal/storage/cypher, "list every KustomizeOverlay
	// in this repo"). The only existing constraint on this label
	// (kustomize_unique, ko.path IS UNIQUE) is not repo-scoped, so without this
	// index a repo-scoped WHERE ko.repo_id = $repo_id predicate falls back to a
	// full KustomizeOverlay label scan -- measured directly against a pinned
	// eshu-nornicdb-pr261:149245885258 instance seeded with 100,000
	// KustomizeOverlay nodes across 5,000 repos (20 per repo): warm median
	// query time for the target repo's 20 rows dropped from 280.7us to
	// 241.7us (p90 385.3us to 311.5us) after this index reached ONLINE (SHOW
	// INDEXES). The pinned NornicDB Bolt transport returns no PROFILE/EXPLAIN
	// plan metadata (reproduced: both return zero rows and a nil plan),
	// matching the documented limitation in
	// (#5410), so
	// wall-clock timing on this discriminating shape is the available proof,
	// not a plan-tree db-hit count.
	"CREATE INDEX kustomize_overlay_repo_id IF NOT EXISTS FOR (ko:KustomizeOverlay) ON (ko.repo_id)",
	// KubernetesWorkload lookup indexes back graph-backed reads of the live
	// workload node (the #388 PR3 RUNS edge anchors on the uid, which the
	// generated uid uniqueness constraint already indexes; cluster_id and
	// namespace back scoped fan-out reads). Without these, a per-cluster or
	// per-namespace read falls back to a KubernetesWorkload label scan.
	"CREATE INDEX kubernetes_workload_cluster_id IF NOT EXISTS FOR (w:KubernetesWorkload) ON (w.cluster_id)",
	"CREATE INDEX kubernetes_workload_namespace IF NOT EXISTS FOR (w:KubernetesWorkload) ON (w.namespace)",
	// The #12236 observability/PagerDuty bridge MATCHes anchor on exact
	// foreign keys: Repository.remote_url (DOCUMENTED_IN),
	// PagerDutyService.provider_id (PAGES_SERVICE), and AlertRule.name
	// (TRIGGERED_BY_RULE). Without these indexes each UNWIND row of a
	// guarded bridge falls back to a label scan; they mirror the
	// single-property lookup pattern used for the KubernetesWorkload pair.
	"CREATE INDEX repository_remote_url IF NOT EXISTS FOR (r:Repository) ON (r.remote_url)",
	// Repository.normalized_remote_url is the canonical HTTPS form of the
	// raw remote the projector writes (#12263). URL bridges match it: the
	// documentation DOCUMENTS_REPO link and the observability runbook
	// DOCUMENTED_IN bridge, whose link targets are normalized while the raw
	// remote keeps the collector's .git or SCP form.
	"CREATE INDEX repository_normalized_remote_url IF NOT EXISTS FOR (r:Repository) ON (r.normalized_remote_url)",
	"CREATE INDEX pagerduty_service_provider_id IF NOT EXISTS FOR (s:PagerDutyService) ON (s.provider_id)",
	"CREATE INDEX alert_rule_name IF NOT EXISTS FOR (a:AlertRule) ON (a.name)",
	// KubernetesNamespace lookup indexes back the planned env-state read
	// `MATCH (n:KubernetesNamespace {cluster_id, namespace}) RETURN
	// n.environment_state` (issue #5651). uidConstraintLabels in
	// schema_tables.go already backs the reducer's uid MERGE
	// (kubernetes/namespace.go) with a uid uniqueness constraint
	// plus, on NornicDB, a matching uid lookup index; these two mirror the
	// KubernetesWorkload cluster_id/namespace pair immediately above for the
	// sibling node label. Without these, a cluster- or namespace-scoped read
	// falls back to a KubernetesNamespace label scan. NornicDB rejects the
	// composite `(cluster_id, namespace)` *constraint* syntax (see the
	// nornicDBMergeLookupIndexes doc comment below); composite *index*
	// support has not been separately verified, so this conservatively
	// follows the established composite-constraint limitation and uses two
	// single-property indexes rather than one composite index.
	"CREATE INDEX kubernetes_namespace_cluster_id IF NOT EXISTS FOR (n:KubernetesNamespace) ON (n.cluster_id)",
	"CREATE INDEX kubernetes_namespace_namespace IF NOT EXISTS FOR (n:KubernetesNamespace) ON (n.namespace)",
	// The #12231 live topology cluster_id indexes anchor the
	// kubernetes/topology writer's per-label stale-node and stale-edge sweeps
	// (MATCH (n:<Label> {cluster_id: $cluster_id})), which would otherwise
	// scan the whole label on every cluster generation.
	"CREATE INDEX kubernetes_service_cluster_id IF NOT EXISTS FOR (n:KubernetesService) ON (n.cluster_id)",
	"CREATE INDEX kubernetes_ingress_cluster_id IF NOT EXISTS FOR (n:KubernetesIngress) ON (n.cluster_id)",
	"CREATE INDEX kubernetes_node_cluster_id IF NOT EXISTS FOR (n:KubernetesNode) ON (n.cluster_id)",
	"CREATE INDEX kubernetes_pvc_cluster_id IF NOT EXISTS FOR (n:KubernetesPVC) ON (n.cluster_id)",
	"CREATE INDEX kubernetes_secret_cluster_id IF NOT EXISTS FOR (n:KubernetesSecret) ON (n.cluster_id)",
	"CREATE INDEX kubernetes_external_secret_cluster_id IF NOT EXISTS FOR (n:KubernetesExternalSecret) ON (n.cluster_id)",
	"CREATE INDEX kubernetes_gateway_route_cluster_id IF NOT EXISTS FOR (n:KubernetesGatewayRoute) ON (n.cluster_id)",
	"CREATE INDEX kubernetes_gitops_application_cluster_id IF NOT EXISTS FOR (n:KubernetesGitOpsApplication) ON (n.cluster_id)",
	// RuntimeDeclaration (runtime, version_major) backs the version-threshold
	// read "runtime = $r AND version_major < $n" (#8816, read by #8817). On the
	// pinned Neo4j a PROFILE over 10,000 declarations in 1,000 repositories
	// plans a NodeIndexSeek on this index (10,066 db hits for a 50-row page);
	// see (#8816). NornicDB
	// registers a composite index under its first property only (see the
	// module_name_lookup comment in schema_tables.go), so there it backs the
	// runtime equality alone.
	"CREATE INDEX runtime_declaration_runtime_major IF NOT EXISTS FOR (d:RuntimeDeclaration) ON (d.runtime, d.version_major)",
	// CloudResource lookup indexes back the AWS relationship edge join
	// (issue #805). The edge projection resolves both endpoints to a
	// CloudResource.uid using an in-memory index built from aws_resource facts,
	// but graph-backed reads (impact, compare, entity-map) anchor on arn,
	// resource_id, and resource_type. Without these, those reads fall back to a
	// CloudResource label scan.
	"CREATE INDEX cloud_resource_arn IF NOT EXISTS FOR (r:CloudResource) ON (r.arn)",
	"CREATE INDEX cloud_resource_resource_id IF NOT EXISTS FOR (r:CloudResource) ON (r.resource_id)",
	"CREATE INDEX cloud_resource_type IF NOT EXISTS FOR (r:CloudResource) ON (r.resource_type)",
	// Backs resolve_entity CloudResource exact and prefix name lookups (#12315)
	// so `MATCH (n:CloudResource) WHERE n.name = $name` and `n.name STARTS WITH $name`
	// plan NodeIndexSeek / NodeIndexSeekByRange instead of a CloudResource label scan.
	"CREATE INDEX cloud_resource_name IF NOT EXISTS FOR (r:CloudResource) ON (r.name)",
	// Backs repository deployed-infrastructure trace and reverse ownership joins
	// (#12222): direct CloudResource.owning_repo_id lookups execute as an
	// indexed seek instead of a CloudResource label scan.
	"CREATE INDEX cloud_resource_owning_repo_id IF NOT EXISTS FOR (r:CloudResource) ON (r.owning_repo_id)",
	// Backs ECR runtime exposure lookup by running image digest (#12550) so
	// `MATCH (r:CloudResource) WHERE r.running_image_digest = candidate_digest`
	// executes as an indexed seek instead of a CloudResource label scan.
	"CREATE INDEX cloud_resource_running_image_digest IF NOT EXISTS FOR (r:CloudResource) ON (r.running_image_digest)",
	// Backs DNSRecord investigation and repository deployed-infrastructure DNS
	// lookups (#12222) so owning_repo_id, normalized_record_name, and
	// record_name anchors execute as indexed seeks instead of DNSRecord label
	// scans; identity lookups seek the d_n_s_record_uid_unique uid constraint.
	"CREATE INDEX dns_record_owning_repo_id IF NOT EXISTS FOR (d:DNSRecord) ON (d.owning_repo_id)",
	"CREATE INDEX dns_record_normalized_record_name IF NOT EXISTS FOR (d:DNSRecord) ON (d.normalized_record_name)",
	"CREATE INDEX dns_record_record_name IF NOT EXISTS FOR (d:DNSRecord) ON (d.record_name)",
	// Secrets/IAM graph-projection node scope lookups back the scoped
	// retract-before-reproject of reducer-owned SecretsIAM* nodes (ADR #1314 §8).
	"CREATE INDEX secrets_iam_service_account_scope_id IF NOT EXISTS FOR (s:SecretsIAMServiceAccount) ON (s.scope_id)",
	"CREATE INDEX secrets_iam_vault_auth_role_scope_id IF NOT EXISTS FOR (v:SecretsIAMVaultAuthRole) ON (v.scope_id)",
	"CREATE INDEX secrets_iam_vault_policy_scope_id IF NOT EXISTS FOR (p:SecretsIAMVaultPolicy) ON (p.scope_id)",
	"CREATE INDEX secrets_iam_secret_metadata_path_scope_id IF NOT EXISTS FOR (s:SecretsIAMSecretMetadataPath) ON (s.scope_id)",
	// Backs IAMWildcardScope scoped DETACH DELETE retraction (#12305) so the
	// retract anchors on NodeIndexSeek instead of an IAMWildcardScope label scan.
	"CREATE INDEX iam_wildcard_scope_scope_id IF NOT EXISTS FOR (n:IAMWildcardScope) ON (n.scope_id)",
	// Backs ToxicCombinationFinding scoped DETACH DELETE retraction and host
	// blast-radius / account / severity filters (#12306).
	"CREATE INDEX toxic_combination_finding_scope_id IF NOT EXISTS FOR (n:ToxicCombinationFinding) ON (n.scope_id)",
	"CREATE INDEX toxic_combination_finding_account_id IF NOT EXISTS FOR (n:ToxicCombinationFinding) ON (n.account_id)",
	"CREATE INDEX toxic_combination_finding_severity IF NOT EXISTS FOR (n:ToxicCombinationFinding) ON (n.severity)",
	"CREATE INDEX toxic_combination_finding_host_uid IF NOT EXISTS FOR (n:ToxicCombinationFinding) ON (n.host_uid)",
	// Backs SSM host application/platform instance_id lookups (#12306).
	"CREATE INDEX ssm_host_application_instance_id IF NOT EXISTS FOR (n:SSMHostApplication) ON (n.instance_id)",
	"CREATE INDEX ssm_host_platform_instance_id IF NOT EXISTS FOR (n:SSMHostPlatform) ON (n.instance_id)",
	// Backs CloudSecurityFinding scoped reads, per-source_service retraction,
	// cross-source dedup_key joins, and severity/category/record_state query
	// filters (#12405).
	"CREATE INDEX cloud_security_finding_scope_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.scope_id)",
	"CREATE INDEX cloud_security_finding_account_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.account_id)",
	"CREATE INDEX cloud_security_finding_severity_label IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.severity_label)",
	"CREATE INDEX cloud_security_finding_source_service IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.source_service)",
	"CREATE INDEX cloud_security_finding_category IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.category)",
	"CREATE INDEX cloud_security_finding_record_state IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.record_state)",
	"CREATE INDEX cloud_security_finding_dedup_key IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.dedup_key)",
	// Backs GET /api/v0/security/cve/{cve_id}/correlation O(log N) seeks on
	// AWS Inspector v2 PACKAGE_VULNERABILITY/<CVE> finding_type values and
	// explicit cve_id properties (#12417).
	"CREATE INDEX cloud_security_finding_finding_type IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.finding_type)",
	"CREATE INDEX cloud_security_finding_cve_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.cve_id)",
	// Backs GET /api/v0/security/findings and /findings/summary time-range
	// (since/until, first_seen_since/first_seen_until), actor identity
	// (remote_ip, principal_arn, access_key_id, role_session_name), and sample
	// filtering (#12855).
	"CREATE INDEX cloud_security_finding_last_seen_at IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.last_seen_at)",
	"CREATE INDEX cloud_security_finding_first_seen_at IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.first_seen_at)",
	"CREATE INDEX cloud_security_finding_actor_remote_ip IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.actor_remote_ip)",
	"CREATE INDEX cloud_security_finding_actor_principal_arn IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.actor_principal_arn)",
	"CREATE INDEX cloud_security_finding_actor_access_key_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.actor_access_key_id)",
	"CREATE INDEX cloud_security_finding_actor_role_session_name IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.actor_role_session_name)",
	"CREATE INDEX cloud_security_finding_is_sample IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.is_sample)",
	// Backs exact finding_arn and finding_id index seeks for PagerDuty
	// incident-to-cloud-security-finding correlation (#12857).
	"CREATE INDEX cloud_security_finding_finding_arn IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.finding_arn)",
	"CREATE INDEX cloud_security_finding_finding_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.finding_id)",
	// Backs ResourceVulnerabilityPosture and TrustedAdvisorCheck scoped reads,
	// retractions, container-image digest lookups, and Security Hub dedup joins (#12455).
	"CREATE INDEX resource_vulnerability_posture_scope_id IF NOT EXISTS FOR (n:ResourceVulnerabilityPosture) ON (n.scope_id)",
	"CREATE INDEX resource_vulnerability_posture_account_id IF NOT EXISTS FOR (n:ResourceVulnerabilityPosture) ON (n.account_id)",
	"CREATE INDEX resource_vulnerability_posture_image_digest IF NOT EXISTS FOR (n:ResourceVulnerabilityPosture) ON (n.image_digest)",
	"CREATE INDEX trusted_advisor_check_scope_id IF NOT EXISTS FOR (n:TrustedAdvisorCheck) ON (n.scope_id)",
	"CREATE INDEX trusted_advisor_check_account_id IF NOT EXISTS FOR (n:TrustedAdvisorCheck) ON (n.account_id)",
	"CREATE INDEX trusted_advisor_check_dedup_key IF NOT EXISTS FOR (n:TrustedAdvisorCheck) ON (n.dedup_key)",
	// CidrBlock and PrefixList lookup indexes back the security-group
	// network-reachability edge join (issue #1135 PR2b) and the internet-exposure
	// read. The edge projection resolves a rule's CIDR/prefix endpoint to a
	// canonical uid (already indexed by the generated uid uniqueness constraint),
	// but graph-backed reads anchor on the human-readable cidr / prefix_list_id and
	// the is_internet flag. Without these, those reads fall back to a label scan.
	"CREATE INDEX cidr_block_cidr IF NOT EXISTS FOR (c:CidrBlock) ON (c.cidr)",
	"CREATE INDEX cidr_block_is_internet IF NOT EXISTS FOR (c:CidrBlock) ON (c.is_internet)",
	"CREATE INDEX prefix_list_prefix_list_id IF NOT EXISTS FOR (p:PrefixList) ON (p.prefix_list_id)",
	// SecurityGroupRule lookup indexes back the network-reachability edge
	// projection (issue #1135 PR2b) and the internet-exposure read. The
	// ALLOWS_INGRESS/EGRESS and TO edges anchor on the rule uid (already indexed
	// by the generated uid uniqueness constraint), but graph-backed reads filter
	// reachability by direction and surface internet-open rules by is_internet.
	// Without these, those reads fall back to a SecurityGroupRule label scan.
	"CREATE INDEX security_group_rule_direction IF NOT EXISTS FOR (r:SecurityGroupRule) ON (r.direction)",
	"CREATE INDEX security_group_rule_is_internet IF NOT EXISTS FOR (r:SecurityGroupRule) ON (r.is_internet)",
	"CREATE INDEX tf_resource_type IF NOT EXISTS FOR (r:TerraformResource) ON (r.resource_type)",
	// Indexes that back the infrastructure resource aggregate (#690)
	// grouped-count hot path on the TerraformResource label (the largest
	// infra label in typical deployments). Aggregates filtered by
	// `category=terraform` plus any of `provider` / `environment` /
	// `resource_service` / `resource_category` are eligible for these
	// indexes. The only matching indexed property on the other infra
	// labels today is `k8s_kind` on K8sResource (declared above), so
	// `category=k8s` + `kind=<value>` is the other supported hot path.
	// Aggregates over Argo CD, Crossplane, Helm, or CloudFormation
	// labels currently fall back to a label-set scan; matching indexes
	// can ship in follow-ups as their volume warrants.
	"CREATE INDEX tf_resource_provider IF NOT EXISTS FOR (r:TerraformResource) ON (r.provider)",
	"CREATE INDEX tf_resource_environment IF NOT EXISTS FOR (r:TerraformResource) ON (r.environment)",
	"CREATE INDEX tf_resource_service IF NOT EXISTS FOR (r:TerraformResource) ON (r.resource_service)",
	"CREATE INDEX tf_resource_category IF NOT EXISTS FOR (r:TerraformResource) ON (r.resource_category)",
	// The infra resource aggregate read model (#6793) serves the
	// content-derived TerraformModule and TerraformOutput nodes from Postgres.
	// The graph keeps only the Terraform state projector's nodes under those
	// labels, read with `WHERE n.evidence_source = $graph_writer_evidence_source`.
	// These indexes make that predicate a seek over a handful of nodes instead
	// of a scan of the whole label.
	"CREATE INDEX tf_module_evidence_source IF NOT EXISTS FOR (m:TerraformModule) ON (m.evidence_source)",
	"CREATE INDEX tf_output_evidence_source IF NOT EXISTS FOR (o:TerraformOutput) ON (o.evidence_source)",
	// Backs the #5443 MATCHES_STATE edge write: the graph writer anchors on
	// `{repo_id, name}` where name is the config-declared bare address (e.g.
	// "aws_instance.web") -- the most selective property available (an
	// address is typically unique within a repo), so this index, not
	// tf_resource_unique's (name, path, line_number) composite, is the
	// intended lookup path.
	"CREATE INDEX tf_resource_name IF NOT EXISTS FOR (r:TerraformResource) ON (r.name)",
	// Backs DomainCloudResourceOwnershipCorrelation (#12462) CloudFormation
	// template name lookups (`MATCH (cf:CloudFormationResource {name: requested_name})`),
	// mirroring tf_resource_name above: cf_resource_unique is a composite
	// (name, path, line_number) constraint that Neo4j cannot use for single-key
	// name seeks.
	"CREATE INDEX cf_resource_name IF NOT EXISTS FOR (r:CloudFormationResource) ON (r.name)",
	// TerraformStateResource property indexes (#5443 P1 review finding).
	// TerraformStateResource joined every query path TerraformResource's six
	// property indexes above back (infra_resource_aggregates.go's per-label
	// aggregate branches and entity_map_resolver.go's terraform candidate
	// lookups both iterate every label in infraCategoryLabels["terraform"] /
	// entityMapResolverQueries' terraform case with the SAME filter clauses
	// regardless of label), so without a matching index those become
	// unindexed TerraformStateResource label scans. Only three of
	// TerraformResource's six sibling properties are ever actually written
	// onto a TerraformStateResource node
	// (canonicalTerraformStateResourceUpsertCypher, tfstate_canonical_writer.go):
	// resource_type, name, and address (name and address both hold the state
	// address; address is the field entity_map_resolver.go actually filters
	// on). provider, environment, resource_service, and resource_category
	// are config-only concepts with no TerraformStateResource equivalent
	// field, so no state-side node ever carries them -- an index there would
	// back a predicate that can never match a single row, so it is
	// deliberately not added.
	//   - tf_state_resource_type backs infra_resource_aggregates.go's
	//     ResourceType/Kind filter clauses
	//     ("(n.resource_type = $resource_type OR ...)",
	//     "(n.kind = $kind OR n.resource_type = $kind OR ...)"), which run
	//     against the TerraformStateResource branch whenever
	//     filter.Category is "terraform" or unset.
	//   - tf_state_resource_name backs entity_map_resolver.go's
	//     `MATCH (n:TerraformStateResource {name: $from})` candidate lookup
	//     (entityMapResolverQueries' "terraform"/"tf"/"terraform_resource"
	//     case and entityMapGenericResolverQueries' fallback), a
	//     bound-property MATCH that falls back to a full label scan without
	//     a backing index on the pinned NornicDB executor.
	//   - tf_state_resource_address backs entity_map_resolver.go's
	//     `MATCH (n:TerraformStateResource {address: $from})` candidate
	//     lookup, which both call sites try BEFORE the name lookup above
	//     (rank 3 vs. rank 5 in the terraform/tf case; the only
	//     TerraformStateResource property lookup besides uid in
	//     entityMapGenericResolverQueries' fallback) -- the higher-priority,
	//     more commonly hit branch, and the one the prior fix missed.
	"CREATE INDEX tf_state_resource_type IF NOT EXISTS FOR (r:TerraformStateResource) ON (r.resource_type)",
	"CREATE INDEX tf_state_resource_name IF NOT EXISTS FOR (r:TerraformStateResource) ON (r.name)",
	"CREATE INDEX tf_state_resource_address IF NOT EXISTS FOR (r:TerraformStateResource) ON (r.address)",
	"CREATE INDEX workload_name IF NOT EXISTS FOR (w:Workload) ON (w.name)",
	"CREATE INDEX workload_repo_id IF NOT EXISTS FOR (w:Workload) ON (w.repo_id)",
	"CREATE INDEX workload_instance_environment IF NOT EXISTS FOR (i:WorkloadInstance) ON (i.environment)",
	"CREATE INDEX workload_instance_workload_id IF NOT EXISTS FOR (i:WorkloadInstance) ON (i.workload_id)",
	"CREATE INDEX workload_instance_repo_id IF NOT EXISTS FOR (i:WorkloadInstance) ON (i.repo_id)",
	// Backs FindRetractCandidateInstanceIDs (#12221): provenance instance
	// candidate discovery anchors on `i:WorkloadInstance {evidence_source: ...}`
	// before testing EXISTS { (i)-[r:USES]->(:CloudResource) ... } so Neo4j
	// plans NodeIndexSeek on this index instead of scanning every WorkloadInstance
	// or CloudResource node.
	"CREATE INDEX workload_instance_evidence_source IF NOT EXISTS FOR (i:WorkloadInstance) ON (i.evidence_source)",
	// Backs DNSRecord scoped delta retraction and lookup (#12224) so retract and
	// scope-keyed queries anchor on NodeIndexSeek instead of label scans.
	"CREATE INDEX dns_record_scope_id IF NOT EXISTS FOR (d:DNSRecord) ON (d.scope_id)",
	// endpoint_repo_id backs the #5385 retirement cascade's Endpoint leg
	// (`MATCH (n:Endpoint {repo_id: r.id}) DETACH DELETE n`): without it the
	// leg falls back to an Endpoint label scan on every path-conflict
	// retirement.
	"CREATE INDEX endpoint_repo_id IF NOT EXISTS FOR (e:Endpoint) ON (e.repo_id)",
	"CREATE INDEX container_image_digest IF NOT EXISTS FOR (i:ContainerImage) ON (i.digest)",
	// Backs DomainCloudResourceOwnershipCorrelation (#12462) OCI repository
	// lookups (`MATCH (img:ContainerImage {repository_id: requested_oci_uid})`)
	// so Neo4j plans NodeIndexSeek instead of a ContainerImage label scan.
	"CREATE INDEX container_image_repository_id IF NOT EXISTS FOR (i:ContainerImage) ON (i.repository_id)",
	"CREATE INDEX container_image_index_digest IF NOT EXISTS FOR (i:ContainerImageIndex) ON (i.digest)",
	"CREATE INDEX container_image_descriptor_digest IF NOT EXISTS FOR (d:ContainerImageDescriptor) ON (d.digest)",
	"CREATE INDEX container_image_tag_observation_ref IF NOT EXISTS FOR (t:ContainerImageTagObservation) ON (t.image_ref)",
	"CREATE INDEX package_ecosystem IF NOT EXISTS FOR (p:Package) ON (p.ecosystem)",
	"CREATE INDEX package_normalized_name IF NOT EXISTS FOR (p:Package) ON (p.normalized_name)",
	// Indexes that back the package-registry aggregate (#689) grouped count
	// hot path. Without these, `MATCH (p:Package) WHERE p.<prop> = $v` falls
	// back to a label scan and the cookbook Area-5 hot path is forfeited.
	"CREATE INDEX package_registry IF NOT EXISTS FOR (p:Package) ON (p.registry)",
	"CREATE INDEX package_namespace IF NOT EXISTS FOR (p:Package) ON (p.namespace)",
	"CREATE INDEX package_package_manager IF NOT EXISTS FOR (p:Package) ON (p.package_manager)",
	"CREATE INDEX package_visibility IF NOT EXISTS FOR (p:Package) ON (p.visibility)",
	"CREATE INDEX package_version_package_id IF NOT EXISTS FOR (v:PackageVersion) ON (v.package_id)",
	"CREATE INDEX package_dependency_package_id IF NOT EXISTS FOR (d:PackageDependency) ON (d.package_id)",
	"CREATE INDEX package_dependency_version_id IF NOT EXISTS FOR (d:PackageDependency) ON (d.version_id)",
	// NOTE: PackageArtifact.version_id and .package_id are read-model
	// properties (set on every node write) but have no backing index today.
	// The #5458 deferred HAS_ARTIFACT edge MATCH anchors on
	// PackageArtifact{uid: ...} (package_registry_artifact_writer.go), which
	// the uidConstraintLabels uid uniqueness constraint already backs; a P2
	// review (#5820) found no query anywhere in the repo filtering
	// PackageArtifact by version_id or package_id, so a package_artifact_
	// version_id/package_artifact_package_id index pair would be unused DDL
	// weight on every artifact write. Add the index in the same change as the
	// query that needs it (a version->artifact or package->artifact traversal
	// read), not speculatively ahead of one.
	//
	// NOTE: RegistryEvent.version_id and .package_id are the same shape of
	// read-model property, with no backing index, for the same reason: the
	// #5458 registry_event slice's deferred HAS_REGISTRY_EVENT edge MATCH
	// anchors on RegistryEvent{uid: ...} (package_registry_event_writer.go),
	// which the uidConstraintLabels uid uniqueness constraint already backs.
	// Mirroring the PackageArtifact review above, a repo-wide search found no
	// query anywhere filtering RegistryEvent by version_id or package_id, so a
	// registry_event_version_id/registry_event_package_id index pair would be
	// unused DDL weight on every event write. Add the index in the same change
	// as the query that needs it, not speculatively ahead of one.
	"CREATE INDEX function_name IF NOT EXISTS FOR (f:Function) ON (f.name)",
	"CREATE INDEX class_name IF NOT EXISTS FOR (c:Class) ON (c.name)",
	// Backs standalone collector scope retirement (#12770) per-label node seeks.
	"CREATE INDEX package_scope_id IF NOT EXISTS FOR (p:Package) ON (p.scope_id)",
	"CREATE INDEX package_version_scope_id IF NOT EXISTS FOR (v:PackageVersion) ON (v.scope_id)",
	"CREATE INDEX package_dependency_scope_id IF NOT EXISTS FOR (d:PackageDependency) ON (d.scope_id)",
	"CREATE INDEX package_artifact_scope_id IF NOT EXISTS FOR (a:PackageArtifact) ON (a.scope_id)",
	"CREATE INDEX registry_event_scope_id IF NOT EXISTS FOR (e:RegistryEvent) ON (e.scope_id)",
	"CREATE INDEX container_image_scope_id IF NOT EXISTS FOR (i:ContainerImage) ON (i.scope_id)",
	"CREATE INDEX container_image_index_scope_id IF NOT EXISTS FOR (i:ContainerImageIndex) ON (i.scope_id)",
	"CREATE INDEX container_image_descriptor_scope_id IF NOT EXISTS FOR (d:ContainerImageDescriptor) ON (d.scope_id)",
	"CREATE INDEX container_image_tag_observation_scope_id IF NOT EXISTS FOR (t:ContainerImageTagObservation) ON (t.scope_id)",
	"CREATE INDEX oci_registry_repository_scope_id IF NOT EXISTS FOR (r:OciRegistryRepository) ON (r.scope_id)",
	"CREATE INDEX oci_image_referrer_scope_id IF NOT EXISTS FOR (ref:OciImageReferrer) ON (ref.scope_id)",
	"CREATE INDEX sbom_document_scope_id IF NOT EXISTS FOR (s:SBOMDocument) ON (s.scope_id)",
	"CREATE INDEX attestation_scope_id IF NOT EXISTS FOR (a:Attestation) ON (a.scope_id)",
	"CREATE INDEX security_alert_scope_id IF NOT EXISTS FOR (a:SecurityAlert) ON (a.scope_id)",
}

// nornicDBMergeLookupIndexes are explicit property indexes required for
// NornicDB's schema-backed MERGE lookup path. Neo4j uniqueness constraints
// already create backing indexes for these schemas; keep this NornicDB-only to
// avoid duplicate-index warnings on Neo4j.
//
// The SourceLocalRecord.scope_id and Parameter.path entries cover labels whose
// composite UNIQUE constraints declared in schemaConstraints are silently
// dropped by nornicDBSchemaConstraint because NornicDB rejects composite
// constraint syntax. Without a backing single-property index, MERGE on those
// labels in the source-local projection writer and the canonical
// HAS_PARAMETER edge falls through to a full label scan, which the comment
// above the source_local_record_unique constraint calls out as O(n²) for
// large-repo projection.
var nornicDBMergeLookupIndexes = []string{
	"CREATE INDEX nornicdb_repository_id_lookup IF NOT EXISTS FOR (r:Repository) ON (r.id)",
	"CREATE INDEX nornicdb_function_legacy_id_lookup IF NOT EXISTS FOR (n:Function) ON (n.id)",
	"CREATE INDEX nornicdb_directory_path_lookup IF NOT EXISTS FOR (d:Directory) ON (d.path)",
	"CREATE INDEX nornicdb_file_path_lookup IF NOT EXISTS FOR (f:File) ON (f.path)",
	"CREATE INDEX nornicdb_workload_id_lookup IF NOT EXISTS FOR (w:Workload) ON (w.id)",
	"CREATE INDEX nornicdb_workload_instance_id_lookup IF NOT EXISTS FOR (i:WorkloadInstance) ON (i.id)",
	"CREATE INDEX nornicdb_platform_id_lookup IF NOT EXISTS FOR (p:Platform) ON (p.id)",
	"CREATE INDEX nornicdb_endpoint_id_lookup IF NOT EXISTS FOR (e:Endpoint) ON (e.id)",
	"CREATE INDEX nornicdb_cloud_action_id_lookup IF NOT EXISTS FOR (a:CloudAction) ON (a.id)",
	"CREATE INDEX nornicdb_codeowner_team_ref_lookup IF NOT EXISTS FOR (t:CodeownerTeam) ON (t.ref)",
	"CREATE INDEX nornicdb_evidence_artifact_id_lookup IF NOT EXISTS FOR (a:EvidenceArtifact) ON (a.id)",
	// KubernetesWorkload has a cluster_id/namespace index pair above but no
	// .id-property index, unlike the other by-id-anchored labels this handler
	// serves. The workload node writer (kubernetes/workload.go) sets w.id = row.uid (the live
	// object identity), and analyze_infra_relationships/getRelationships anchors
	// its MATCH on n.id; without this index that anchor falls back to a
	// KubernetesWorkload label scan (#5436).
	"CREATE INDEX nornicdb_kubernetes_workload_id_lookup IF NOT EXISTS FOR (w:KubernetesWorkload) ON (w.id)",
	"CREATE INDEX nornicdb_environment_name_lookup IF NOT EXISTS FOR (e:Environment) ON (e.name)",
	"CREATE INDEX nornicdb_source_local_record_scope_lookup IF NOT EXISTS FOR (n:SourceLocalRecord) ON (n.scope_id)",
	"CREATE INDEX nornicdb_parameter_path_lookup IF NOT EXISTS FOR (n:Parameter) ON (n.path)",
	// RuntimeDeclaration's five-part identity constraint is composite, which
	// nornicDBSchemaConstraint drops, so the reducer MERGE needs this
	// single-property lookup to avoid a label scan per row (#8816).
	"CREATE INDEX nornicdb_runtime_declaration_repo_id_lookup IF NOT EXISTS FOR (d:RuntimeDeclaration) ON (d.repo_id)",
}
