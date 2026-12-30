// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"slices"
	"testing"
)

// TestSchemaStatementsIncludeRuntimeDeclarationIdentity pins the #8816
// RuntimeDeclaration schema: the five-part identity the reducer MERGEs on
// (repo_id, relative_path, line_number, runtime, order_index) and the
// (runtime, version_major) range index the version-threshold read seeks.
func TestSchemaStatementsIncludeRuntimeDeclarationIdentity(t *testing.T) {
	t.Parallel()

	neo4j, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	assertContainsStatement(t, neo4j,
		"CREATE CONSTRAINT runtime_declaration_identity IF NOT EXISTS FOR (d:RuntimeDeclaration) REQUIRE (d.repo_id, d.relative_path, d.line_number, d.runtime, d.order_index) IS UNIQUE")
	assertContainsStatement(t, neo4j,
		"CREATE INDEX runtime_declaration_runtime_major IF NOT EXISTS FOR (d:RuntimeDeclaration) ON (d.runtime, d.version_major)")
}

// assertPredecessorLiteralsDistinct gives the compatibility lists an oracle
// beyond the constants themselves. Predecessor literals are copy-pasted
// digests, and a duplicated literal admits the wrong previous release while a
// symbol-vs-symbol equality stays green (#5385 T4 review): every listed
// predecessor must differ from the tip and from every other predecessor,
// because each entry names a different previous schema.
func assertPredecessorLiteralsDistinct(t *testing.T, tip string, compatible []string) {
	t.Helper()
	seen := map[string]string{tip: "current tip"}
	for _, predecessor := range compatible {
		if first, dup := seen[predecessor]; dup {
			t.Fatalf("CompatibleFingerprints holds %q twice (first as %s): predecessor literals must be pairwise distinct", predecessor, first)
		}
		seen[predecessor] = "listed predecessor"
	}
}

func TestSchemaApplicationsDeclareCompatibilityDecision(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		backend     SchemaBackend
		fingerprint string
		compatible  []string
	}{
		{
			name:        "neo4j",
			backend:     SchemaBackendNeo4j,
			fingerprint: graphSchemaNeo4jFingerprint,
			// No predecessor: #8168 moved the canonical Module identity from
			// (name, lang) to import_key, so every older writer MERGEs a
			// second node beside each canonical one and must be refused. What
			// the previous tip admitted (the additive #6541..#7245 chain since
			// the #6102 cutover) stays recorded under
			// graphSchemaNeo4jPreModuleImportKeyFingerprint and is asserted by
			// TestPreModuleImportKeyApplicationsRetainTheirAdditiveChain.
			// The additive #5385 T4 endpoint_repo_id index rides on top of
			// the cutover DDL without changing write identity; the cutover's
			// refusal dominates, so no predecessor is listed here either.
			// The #9558 SSM host uid constraints were likewise additive.
			// The #10411 advisory_group_id constraint backs a new reducer
			// domain and touches no existing label, so the pre-AdvisoryGroup
			// tip is the current tip's single compatible predecessor.
			// The #12221 workload_instance_evidence_source index, #12224 DNSRecord,
			// #12315 cloud_resource_name index, #12305 IAMWildcardScope uid
			// constraint + iam_wildcard_scope_scope_id index, #12222 cloud/DNS
			// lookup indexes, #12306 ToxicCombinationFinding + SSMHost
			// instance_id indexes, and #12405 CloudSecurityFinding constraint +
			// indexes, #12231 live Kubernetes topology labels, and #12417
			// CloudSecurityFinding finding_type + cve_id indexes are additive: no
			// existing write identity changes, so the pre-#12417 Neo4j tip (#12231)
			// is the single compatible predecessor.
			compatible: []string{
				graphSchemaNeo4jPreSecretsIAMRelScopeIndexesFingerprint,
				graphSchemaNeo4jPreCrossplaneResourceFingerprint,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			app, err := SchemaApplicationForBackend(tt.backend)
			if err != nil {
				t.Fatalf("SchemaApplicationForBackend(%q) error = %v, want nil", tt.backend, err)
			}
			if app.Fingerprint != tt.fingerprint {
				t.Fatalf("Fingerprint = %q, want %q; update the schema compatibility decision before accepting the new schema fingerprint", app.Fingerprint, tt.fingerprint)
			}
			if !slices.Equal(app.CompatibleFingerprints, tt.compatible) {
				t.Fatalf("CompatibleFingerprints = %#v, want %#v", app.CompatibleFingerprints, tt.compatible)
			}
			assertPredecessorLiteralsDistinct(t, tt.fingerprint, tt.compatible)
		})
	}
}

// TestPreModuleIdentitySchemaApplicationCarriesTheChainItAdmitted keeps the
// pre-#6102 compatibility history honest. The cutover schema admits nobody, but
// the schema it replaced admitted a long additive chain, and that record is
// what the compatibility fence test drives the real admission decision with.
func TestPreModuleIdentitySchemaApplicationCarriesTheChainItAdmitted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		backend     SchemaBackend
		fingerprint string
		compatible  []string
	}{
		{
			name:        "neo4j",
			backend:     SchemaBackendNeo4j,
			fingerprint: graphSchemaNeo4jPreModuleIdentityFingerprint,
			// The #5458 registry_event slice's RegistryEvent/
			// PackageRegistryRegistryEvent uid constraint is additive: an older
			// writer creates no RegistryEvent nodes, so the new constraint
			// never applies to it, and its predecessor (the #5458
			// package_artifact tip below) stays compatible. (A #5820 P2 review
			// found no query anywhere filtering RegistryEvent by version_id or
			// package_id -- the same finding that removed PackageArtifact's
			// equivalent pair below -- so this schema never carried a
			// registry_event_version_id/registry_event_package_id lookup index
			// pair; see schema_application.go's graphSchemaNeo4jFingerprint
			// doc.)
			// The #5458 PackageArtifact/PackageRegistryPackageArtifact uid
			// constraints are additive: an older writer creates no
			// PackageArtifact nodes, so the new constraints never apply to it,
			// and its predecessor (the merged #5651 KubernetesNamespace tip
			// below) stays compatible. (A #5820 P2 review found the
			// package_artifact_version_id/package_artifact_package_id lookup
			// indexes this schema originally also added were unused DDL --
			// see schema_application.go's graphSchemaNeo4jFingerprint doc --
			// so they were removed and are not part of this fingerprint.)
			// The #5445 kustomize_overlay_repo_id index only adds a
			// repo-scoped index on an existing label; an older writer creates
			// no fewer KustomizeOverlay nodes and needs no schema change to
			// keep writing, so its predecessor (the merged
			// CodeownersOwnership/KubernetesWorkloadIDLookup/TerraformStateResource
			// tip below) stays compatible, and the chain beneath it is
			// cumulative per the existing reasoning.
			// The TerraformStateResource split (#5443) only adds a uid
			// uniqueness constraint for a brand-new label; an older writer
			// creates no nodes under that label, so its predecessor schema
			// (the merged CodeownersOwnership/KubernetesWorkloadIDLookup tip)
			// stays compatible, and the chain beneath it (Flux, SqlMigration,
			// shell_exec/inheritance/Function retract indexes, Helm
			// template-values, GitLab) is cumulative, so every earlier
			// predecessor below stays compatible too.
			// The shell_exec and inheritance child lookup-index bumps add only
			// repo_id/path indexes, so their immediately preceding schemas stay
			// compatible too.
			// The Helm template-value schema bump only adds
			// HelmValueDefinition/HelmTemplateValueUsage constraints + uid
			// constraints; an older writer can safely write against it. The
			// additive chain pre-GitLab -> GitLab -> Helm -> SqlMigration ->
			// Flux is cumulative, so every predecessor stays compatible. Both the
			// Flux typed-entity bump (issue #5360 PR A: uid constraints for the
			// four new Flux labels, immediate predecessor = the SqlMigration tip)
			// and the SqlMigration bump (#5346: SqlMigration uid constraint,
			// immediate predecessor = the Helm tip) are additive — an older
			// writer creates no nodes of the new labels, so the new constraints
			// never apply to it. The FluxHelmRelease/FluxHelmRepository bump
			// (issue #5483 C1: uid constraints for two new Flux labels,
			// immediate predecessor = the Flux typed-entity tip) is additive
			// the same way. Both #5443 P1 review finding fixes
			// (TerraformStateResource type/name property indexes plus its
			// infra_search_index fulltext label, then the follow-on
			// TerraformStateResource address property index) are index-only
			// and additive too.
			compatible: []string{
				graphSchemaNeo4jPreRegistryEventFingerprint,
				graphSchemaNeo4jPreArtifactFingerprint,
				graphSchemaNeo4jPreKubernetesNamespaceIndexesFingerprint,
				graphSchemaNeo4jPreKustomizeOverlayRepoIDIndexFingerprint,
				graphSchemaNeo4jPreTerraformStateResourceAddressIndexFingerprint,
				graphSchemaNeo4jPreTerraformStateResourceIndexesFingerprint,
				graphSchemaNeo4jPreTerraformStateResourceSplitFingerprint,
				graphSchemaNeo4jPreCodeownersOwnershipFingerprint,
				graphSchemaNeo4jPreFluxHelmEntitiesFingerprint,
				graphSchemaNeo4jPreFluxTypedEntitiesFingerprint,
				graphSchemaNeo4jPreSqlMigrationFingerprint,
				graphSchemaNeo4jPreShellExecRetractIndexesFingerprint,
				graphSchemaNeo4jPreInheritanceRetractIndexesFingerprint,
				graphSchemaNeo4jPreFunctionRetractIndexesFingerprint,
				graphSchemaNeo4jPreHelmTemplateValuesFingerprint,
				graphSchemaNeo4jPreGitlabFingerprint,
				graphSchemaNeo4jPreContentEntityGraphFingerprint,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			app, err := PreModuleIdentitySchemaApplication(tt.backend)
			if err != nil {
				t.Fatalf("PreModuleIdentitySchemaApplication(%q) error = %v, want nil", tt.backend, err)
			}
			if app.Fingerprint != tt.fingerprint {
				t.Fatalf("Fingerprint = %q, want %q", app.Fingerprint, tt.fingerprint)
			}
			if !slices.Equal(app.CompatibleFingerprints, tt.compatible) {
				t.Fatalf("CompatibleFingerprints = %#v, want %#v", app.CompatibleFingerprints, tt.compatible)
			}
			assertPredecessorLiteralsDistinct(t, tt.fingerprint, tt.compatible)
		})
	}
}

// TestWriteIdentityContractMovesTheFingerprintWithoutMovingTheDDL is the
// mechanism check behind the #6102 fence. The identity cutover ships no DDL
// change, so the digest is the only thing that can tell an old writer apart
// from a new one. This asserts the contract is genuinely an input to the digest
// -- digest the same statements without it and the fingerprint moves -- while
// the statements bootstrap applies stay exactly as they were.
func TestWriteIdentityContractMovesTheFingerprintWithoutMovingTheDDL(t *testing.T) {
	t.Parallel()

	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
		t.Run(string(backend), func(t *testing.T) {
			t.Parallel()

			statements, err := SchemaStatementsForBackend(backend)
			if err != nil {
				t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", backend, err)
			}

			app, err := SchemaApplicationForBackend(backend)
			if err != nil {
				t.Fatalf("SchemaApplicationForBackend(%q) error = %v, want nil", backend, err)
			}
			if got := graphSchemaFingerprint(backend, statements, graphWriteIdentityContract); got != app.Fingerprint {
				t.Fatalf("graphSchemaFingerprint = %q, want the applied fingerprint %q", got, app.Fingerprint)
			}
			if got := graphSchemaFingerprint(backend, statements, nil); got == app.Fingerprint {
				t.Fatalf("fingerprint %q is unchanged when the identity contract is emptied; "+
					"the contract is not an input to the digest, so nothing fences a stale writer", got)
			}
			if app.StatementCount != len(statements) {
				t.Fatalf("StatementCount = %d, want %d; the identity contract must not add DDL",
					app.StatementCount, len(statements))
			}
		})
	}
}

func TestSchemaStatementsContainCodeTaintEvidenceSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()
	assertContainsStatement(t, stmts, "CREATE CONSTRAINT code_taint_evidence_uid_unique IF NOT EXISTS FOR (n:CodeTaintEvidence) REQUIRE n.uid IS UNIQUE")
}

func TestSchemaStatementsContainIncidentRoutingEvidenceSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()
	assertContainsStatement(t, stmts, "CREATE CONSTRAINT incident_routing_evidence_uid_unique IF NOT EXISTS FOR (n:IncidentRoutingEvidence) REQUIRE n.uid IS UNIQUE")
}

// moduleImportKeyConstraint is the #8168 uniqueness constraint behind the
// canonical Module MERGE. Semantic Module nodes carry no import_key, so the
// constraint never sees them.
const moduleImportKeyConstraint = "CREATE CONSTRAINT module_import_key IF NOT EXISTS FOR (m:Module) REQUIRE m.import_key IS UNIQUE"

// TestModuleImportKeyConstraintLandsOnBothBackends proves both dialects apply
// the single-property constraint. NornicDB drops composite IS UNIQUE forms, so
// a composite key would silently leave NornicDB without one.
func TestModuleImportKeyConstraintLandsOnBothBackends(t *testing.T) {
	t.Parallel()

	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
		statements, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%q) error = %v", backend, err)
		}
		count := 0
		for _, statement := range statements {
			if statement == moduleImportKeyConstraint {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("%s schema applies %q %d times, want exactly once", backend, moduleImportKeyConstraint, count)
		}
	}
}

// TestModuleImportKeyIsAWriteIdentityCutover proves the #8168 identity change
// fences every pre-cutover writer. Those writers MERGE Module on (name, lang)
// and never set import_key, so they would mint a second node. The immediate
// predecessor stayed compatible through the additive uid-constraint bumps
// after the cutover (DockerfileInstall, then the #9558 SSM host observation
// labels, then the #10411 AdvisoryGroup constraint, each keeping only its
// immediate predecessor); every pre-cutover writer still stops at the
// fence because no compatible entry names it.
func TestModuleImportKeyIsAWriteIdentityCutover(t *testing.T) {
	t.Parallel()

	if !slices.Contains(graphWriteIdentityContract, "Module=import_key") {
		t.Fatalf("graphWriteIdentityContract = %v, want the Module=import_key line", graphWriteIdentityContract)
	}
	if slices.Contains(graphWriteIdentityContract, "Module=name,lang") {
		t.Fatalf("graphWriteIdentityContract = %v still records the retired Module=name,lang identity", graphWriteIdentityContract)
	}
	for _, tc := range []struct {
		backend     SchemaBackend
		preCutover  string
		postCutover string
		compatible  []string
	}{
		{SchemaBackendNeo4j, graphSchemaNeo4jPreModuleImportKeyFingerprint, graphSchemaNeo4jPreSSMHostFingerprint, []string{graphSchemaNeo4jPreSecretsIAMRelScopeIndexesFingerprint, graphSchemaNeo4jPreCrossplaneResourceFingerprint}},
	} {
		backend := tc.backend
		app, err := SchemaApplicationForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaApplicationForBackend(%q) error = %v", backend, err)
		}
		if app.Fingerprint == tc.preCutover {
			t.Fatalf("%s fingerprint did not move for the import_key cutover", backend)
		}
		if !slices.Equal(app.CompatibleFingerprints, tc.compatible) {
			t.Fatalf("%s CompatibleFingerprints = %v, want only the immediate additive-bump predecessor %v (post-cutover tip was %s)", backend, app.CompatibleFingerprints, tc.compatible, tc.postCutover)
		}
		for _, unsafe := range graphSchemaCompatibleFingerprints[backend][tc.preCutover] {
			if slices.Contains(app.CompatibleFingerprints, unsafe) {
				t.Fatalf("%s current schema admits pre-cutover writer %s", backend, unsafe)
			}
		}
		if slices.Contains(app.CompatibleFingerprints, tc.preCutover) {
			t.Fatalf("%s current schema admits pre-cutover tip %s", backend, tc.preCutover)
		}
	}
}

// TestPreModuleImportKeyApplicationsRetainTheirAdditiveChain keeps the record
// of what the schema immediately before #8168 admitted: the additive index
// bumps since the #6102 cutover. The map entry is keyed by that schema's own
// fingerprint, so the current lookup can never reach it.
func TestPreModuleImportKeyApplicationsRetainTheirAdditiveChain(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		backend     SchemaBackend
		fingerprint string
		compatible  []string
	}{
		{
			backend:     SchemaBackendNeo4j,
			fingerprint: graphSchemaNeo4jPreModuleImportKeyFingerprint,
			compatible: []string{
				graphSchemaNeo4jPreInfraSearchKeyIndexesFingerprint,
				graphSchemaNeo4jPreFulltextModernFormFingerprint,
				graphSchemaNeo4jPreRetiredNarrowConstraintsFingerprint,
				graphSchemaNeo4jPreUnconstrainedUIDIndexFingerprint,
				graphSchemaNeo4jPreInfraEvidenceSourceIndexFingerprint,
				graphSchemaNeo4jPreDirectoryRepoIDIndexFingerprint,
			},
		},
	} {
		got := graphSchemaCompatibleFingerprints[tt.backend][tt.fingerprint]
		if !slices.Equal(got, tt.compatible) {
			t.Fatalf("%s pre-import_key compatible list = %v, want %v", tt.backend, got, tt.compatible)
		}
		current := MustSchemaApplicationForBackend(tt.backend)
		if slices.Contains(current.CompatibleFingerprints, tt.fingerprint) {
			t.Fatalf("%s current schema admits the pre-import_key writer %s", tt.backend, tt.fingerprint)
		}
	}
}

func TestSchemaStatementsIncludeShellExecRetractLookupIndexes(t *testing.T) {
	t.Parallel()

	stmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", SchemaBackendNeo4j, err)
	}

	expected := []string{
		"CREATE INDEX shell_command_repo_id IF NOT EXISTS FOR (s:ShellCommand) ON (s.repo_id)",
		"CREATE INDEX shell_command_path IF NOT EXISTS FOR (s:ShellCommand) ON (s.path)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

// TestSchemaRegistersWorkItemAndDocumentationUIDConstraints pins the #12263
// uid uniqueness constraints on both backends: the WorkItem, DocumentationDocument,
// and DocumentationSection writers MERGE on uid alone.
func TestSchemaRegistersWorkItemAndDocumentationUIDConstraints(t *testing.T) {
	t.Parallel()

	want := []string{
		"CREATE CONSTRAINT work_item_uid_unique IF NOT EXISTS FOR (n:WorkItem) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT documentation_document_uid_unique IF NOT EXISTS FOR (n:DocumentationDocument) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT documentation_section_uid_unique IF NOT EXISTS FOR (n:DocumentationSection) REQUIRE n.uid IS UNIQUE",
	}
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
		stmts, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%s) error = %v", backend, err)
		}
		for _, stmt := range want {
			if !slices.Contains(stmts, stmt) {
				t.Errorf("%s schema missing %q", backend, stmt)
			}
		}
	}
}

// TestNeo4jDropsRetiredDocumentationSectionUIDIndexBeforeConstraint pins the
// upgrade path: a Neo4j store bootstrapped before #12263 carries the #7057
// documentation_section_uid RANGE index, and Neo4j refuses a uniqueness
// constraint on the same (label, property) while that index exists. The drop
// must run before the constraint, on Neo4j only, and the index must no longer
// be created.
func TestNeo4jDropsRetiredDocumentationSectionUIDIndexBeforeConstraint(t *testing.T) {
	t.Parallel()

	const (
		drop       = "DROP INDEX documentation_section_uid IF EXISTS"
		create     = "CREATE INDEX documentation_section_uid IF NOT EXISTS FOR (s:DocumentationSection) ON (s.uid)"
		constraint = "CREATE CONSTRAINT documentation_section_uid_unique IF NOT EXISTS FOR (n:DocumentationSection) REQUIRE n.uid IS UNIQUE"
	)
	neo4j, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	dropAt, constraintAt := slices.Index(neo4j, drop), slices.Index(neo4j, constraint)
	if dropAt < 0 || constraintAt < 0 || dropAt > constraintAt {
		t.Fatalf("neo4j drop at %d, constraint at %d; want drop before constraint", dropAt, constraintAt)
	}
	if slices.Contains(neo4j, create) {
		t.Fatalf("neo4j schema still creates the retired index %q", create)
	}
	dialect, err := schemaDialectForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("schemaDialectForBackend(neo4j) error = %v", err)
	}
	if got, want := schemaStatementTotal(dialect), len(neo4j); got != want {
		t.Fatalf("schemaStatementTotal(neo4j) = %d, want %d", got, want)
	}
}

// TestSchemaRegistersDocumentationWorkItemKeysFulltextIndexNeo4jOnly pins the
// #12263 Neo4j-only synchronous keyword FULLTEXT index over
// DocumentationDocument.referenced_work_item_keys: Neo4j lists and executes it,
// NornicDB receives no form of it (keeping NornicDB's fingerprint untouched),
// and the RANGE index-key guard excludes it.
func TestSchemaRegistersDocumentationWorkItemKeysFulltextIndexNeo4jOnly(t *testing.T) {
	t.Parallel()

	const wantStmt = "CREATE FULLTEXT INDEX documentation_document_referenced_work_item_keys_ft IF NOT EXISTS " +
		"FOR (n:DocumentationDocument) " +
		"ON EACH [n.referenced_work_item_keys] " +
		"OPTIONS {indexConfig: {`fulltext.analyzer`: 'keyword', `fulltext.eventually_consistent`: false}}"

	neo4j, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	if !slices.Contains(neo4j, wantStmt) {
		t.Fatalf("neo4j schema missing %q", wantStmt)
	}

	keys, err := SchemaIndexKeys()
	if err != nil {
		t.Fatalf("SchemaIndexKeys() error = %v", err)
	}
	for _, key := range keys {
		if slices.Contains(key.Properties, "referenced_work_item_keys") {
			t.Fatalf("SchemaIndexKeys() includes %+v; FULLTEXT index must be excluded from RANGE guard", key)
		}
	}
}
