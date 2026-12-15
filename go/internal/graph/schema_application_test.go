// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"slices"
	"testing"
)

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
			compatible: []string{graphSchemaNeo4jPreCloudSecurityFindingActorSampleIndexesFingerprint},
		},
		{
			name:        "nornicdb",
			backend:     SchemaBackendNornicDB,
			fingerprint: graphSchemaNornicDBFingerprint,
			// No predecessor, for the same #8168 import_key cutover (the
			// #5385 T4 endpoint_repo_id index rides on top without changing
			// write identity, and the cutover's refusal dominates here too).
			// The #11535 uid lookup index retirement is DDL-only here too:
			// writers MERGE on uid and never emit indexes, so the
			// pre-#11535 tip stays the single compatible predecessor.
			// The #12221 workload_instance_evidence_source index, #12224 DNSRecord,
			// #12315 cloud_resource_name index, #12305 IAMWildcardScope uid
			// constraint + iam_wildcard_scope_scope_id index, #12222 cloud/DNS
			// lookup indexes, #12306 ToxicCombinationFinding + SSMHost
			// instance_id indexes, and #12405 CloudSecurityFinding constraint +
			// indexes, #12231 live Kubernetes topology labels, and #12417
			// CloudSecurityFinding finding_type + cve_id indexes are additive: no
			// existing write identity changes, so the pre-#12417 NornicDB tip
			// (#12231) is the single compatible predecessor.
			compatible: []string{graphSchemaNornicDBPreCloudSecurityFindingActorSampleIndexesFingerprint},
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
		{
			name:        "nornicdb",
			backend:     SchemaBackendNornicDB,
			fingerprint: graphSchemaNornicDBPreModuleIdentityFingerprint,
			compatible: []string{
				graphSchemaNornicDBPreRegistryEventFingerprint,
				graphSchemaNornicDBPreArtifactFingerprint,
				graphSchemaNornicDBPreKubernetesNamespaceIndexesFingerprint,
				graphSchemaNornicDBPreKustomizeOverlayRepoIDIndexFingerprint,
				graphSchemaNornicDBPreTerraformStateResourceAddressIndexFingerprint,
				graphSchemaNornicDBPreTerraformStateResourceIndexesFingerprint,
				graphSchemaNornicDBPreTerraformStateResourceSplitFingerprint,
				graphSchemaNornicDBPreCodeownersOwnershipFingerprint,
				graphSchemaNornicDBPreKubernetesWorkloadIDLookupFingerprint,
				graphSchemaNornicDBPreFluxHelmEntitiesFingerprint,
				graphSchemaNornicDBPreFluxTypedEntitiesFingerprint,
				graphSchemaNornicDBPreSqlMigrationFingerprint,
				graphSchemaNornicDBPreFunctionLegacyIDLookupFingerprint,
				graphSchemaNornicDBPreShellExecRetractIndexesFingerprint,
				graphSchemaNornicDBPreInheritanceRetractIndexesFingerprint,
				graphSchemaNornicDBPreFunctionRetractIndexesFingerprint,
				graphSchemaNornicDBPreHelmTemplateValuesFingerprint,
				graphSchemaNornicDBPreGitlabFingerprint,
				graphSchemaNornicDBPreContentEntityGraphFingerprint,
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

	for _, backend := range []SchemaBackend{SchemaBackendNeo4j, SchemaBackendNornicDB} {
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
