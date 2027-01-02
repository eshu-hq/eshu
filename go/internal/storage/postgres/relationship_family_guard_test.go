// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scope"
)

// Guard locals bind the shipped engine query shapes to short package-level
// names so the strings.Contains haystack reads as the haystack: gocritic's
// argOrder heuristic misreads a package-qualified first argument as the
// needle. The values still derive from the backfill package's shipped
// constants, never from hand copies.
var (
	guardedDeferredScopedQuery   = backfill.ListDeferredScopedRelationshipFactRecordsQuery
	guardedPayloadFilterSQL      = backfill.DeferredRelationshipFamilyPayloadFactsFilterSQL
	guardedCandidatePredicateSQL = backfill.DeferredRelationshipFamilyCandidatePredicateSQL
	guardedFluxMarkerSQL         = backfill.DeferredRelationshipFamilyFluxGitRepositoryMarkerSQL
	guardedPathSQL               = backfill.DeferredRelationshipFamilyPathSQL
	guardedSaltMarkerSQL         = backfill.DeferredRelationshipFamilySaltGitfsContentMarkerSQL
)

func TestDeferredRelationshipFamilyGuardWrapsPayloadScanningArms(t *testing.T) {
	t.Parallel()

	if !strings.Contains(guardedDeferredScopedQuery, guardedPayloadFilterSQL) {
		t.Fatalf(
			"deferred scoped relationship query does not build the payload-scanning arm from relationship-family facts",
		)
	}

	for _, want := range []string{
		"relationship_family_payload_facts AS MATERIALIZED",
		"lower(fact.payload::text) AS payload_lower",
		"FROM relationship_family_payload_facts AS fact\n        WHERE fact.payload_lower LIKE ANY($1)",
	} {
		if !strings.Contains(guardedDeferredScopedQuery, want) {
			t.Fatalf("deferred scoped relationship query lost guarded payload arm fragment %q", want)
		}
	}

	forbiddenUnguardedPayloadScan := "FROM source_facts AS fact\n        WHERE fact.payload_lower"
	if strings.Contains(guardedDeferredScopedQuery, forbiddenUnguardedPayloadScan) {
		t.Fatalf("deferred scoped relationship query still scans payload_lower directly from source_facts")
	}

	for _, want := range []string{
		"relationship_reference_candidate_keys AS ref",
		"position('|' || catalog_repo_id.reference_key || '|' in ref.reference_key) > 0",
		"ref.scope_id = $3",
		"FROM relationship_family_payload_facts AS fact\n        WHERE NOT EXISTS (",
		"fact.own_repo_id = $6 AND $5::text IS NOT NULL AND fact.payload_lower ~ $5",
	} {
		if !strings.Contains(guardedDeferredScopedQuery, want) {
			t.Fatalf("deferred scoped relationship query lost required repo-id arm fragment %q", want)
		}
	}
}

func TestDeferredRelationshipFamilyGuardNarrowsBeforeReferenceJoin(t *testing.T) {
	t.Parallel()

	sourcePredicate := "AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')\n      AND " +
		guardedCandidatePredicateSQL
	for _, want := range []string{
		sourcePredicate,
		"candidate_reference_keys AS MATERIALIZED",
		"JOIN relationship_reference_candidate_keys AS ref\n      ON ref.fact_id = fact.fact_id",
		"FROM candidate_reference_keys AS ref\n        JOIN unnest($2::text[], $7::text[])",
	} {
		if !strings.Contains(guardedDeferredScopedQuery, want) {
			t.Fatalf("deferred scoped relationship query does not narrow before reference join; missing %q", want)
		}
	}
	forbiddenCrossProduct := "FROM relationship_reference_candidate_keys AS ref\n          JOIN unnest($2::text[], $7::text[])"
	if strings.Contains(guardedDeferredScopedQuery, forbiddenCrossProduct) {
		t.Fatal("deferred scoped relationship query still joins every partition reference row to every catalog key")
	}
}

func TestRelationshipFamilyOldQueryReconstructsShippedShape(t *testing.T) {
	t.Parallel()

	oldQuery := relationshipFamilyOldQuery(t)
	for _, want := range []string{
		"FROM relationship_family_payload_facts AS fact\n        WHERE EXISTS (",
		"FROM relationship_reference_candidate_keys AS ref\n          JOIN unnest($2::text[], $7::text[])",
	} {
		if !strings.Contains(oldQuery, want) {
			t.Fatalf("old relationship-family proof query missing shipped fragment %q", want)
		}
	}
	for _, forbidden := range []string{
		"candidate_reference_keys AS MATERIALIZED",
		"FROM candidate_reference_keys AS ref",
	} {
		if strings.Contains(oldQuery, forbidden) {
			t.Fatalf("old relationship-family proof query retained new fragment %q", forbidden)
		}
	}
}

func TestDeferredRelationshipFamilyGuardKeepsExtractorFamilies(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"'gcp_cloud_relationship'",
		"'terraform'",
		"'terraform_hcl'",
		"'terraform_template_text'",
		"'terragrunt'",
		"'helm'",
		"'argocd'",
		"'dockerfile'",
		"'docker_compose'",
		"'github_actions_workflow'",
		"LIKE 'ansible_%'",
		"\\.(tf|tf\\.json|tfvars|tfvars\\.json|hcl|tpl)",
		"chart\\.ya?ml",
		"kustomization\\.ya?ml",
		"docker-compose\\.ya?ml",
		"\\.github/workflows",
		"(playbooks|roles|group_vars|host_vars|inventories)",
	} {
		if !strings.Contains(guardedCandidatePredicateSQL, want) {
			t.Fatalf("relationship-family predicate missing extractor-family fragment %q", want)
		}
	}
}

func TestDeferredRelationshipFamilyGuardKeepsDockerfileAndJenkinsfilePrefixes(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"dockerfile(\\.[^/]*)?",
		"jenkinsfile(\\.[^/]*)?",
	} {
		if !strings.Contains(guardedCandidatePredicateSQL, want) {
			t.Fatalf("relationship-family predicate missing prefix basename fragment %q", want)
		}
	}
}

func TestDeferredRelationshipFamilyGuardKeepsArgoCDCarveOuts(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"argocd/.*\\.ya?ml",
		"applicationsets?/.*\\.ya?ml",
		"CASE",
		"\\.ya?ml$",
		"kind: application",
		"kind: applicationset",
		"ELSE false",
	} {
		if !strings.Contains(guardedCandidatePredicateSQL, want) {
			t.Fatalf("relationship-family predicate missing ArgoCD/ApplicationSet carve-out %q", want)
		}
	}
}

func TestDeferredRelationshipFamilyGuardKeepsSaltGitfsFallback(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"gitfs_remotes",
		"(^|\\n)gitfs_remotes[[:space:]]*:",
	} {
		if !strings.Contains(guardedCandidatePredicateSQL, want) {
			t.Fatalf("relationship-family predicate missing Salt gitfs fallback fragment %q", want)
		}
	}
}

// TestDeferredRelationshipFamilyGuardKeepsFluxGitRepositoryCarveOut pins the
// #5483 C2 fix: the deferred backfill candidate predicate must admit a "file"
// fact whose parsed_file_data captured a non-empty flux_git_repositories array,
// so the corpus-wide re-discovery can recover the cross-repo DEPLOYS_FROM edge
// on a catalog change (source-before-target ordering, or an existing repo's
// remote_url change). Without this arm a Flux GitRepository file fact — which
// carries no artifact_type, no content, and can live under any path — matches
// no other arm and is silently dropped from the deferred load.
func TestDeferredRelationshipFamilyGuardKeepsFluxGitRepositoryCarveOut(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'flux_git_repositories') = 'array'",
		"jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'flux_git_repositories') > 0",
	} {
		if !strings.Contains(guardedCandidatePredicateSQL, want) {
			t.Fatalf("relationship-family predicate missing Flux GitRepository carve-out fragment %q", want)
		}
	}
	// The empty-array guard is load-bearing: the YAML parser serializes an empty
	// flux_git_repositories: [] into every YAML file's parsed_file_data, so a
	// bare key-presence test would admit every YAML file (the #3624 empty-struct-
	// key false-positive class). The array-length check prevents that.
	if !strings.Contains(guardedFluxMarkerSQL, "> 0") {
		t.Fatal("Flux GitRepository carve-out must require a NON-EMPTY parsed array, never bare key presence")
	}
}

func TestDeferredRelationshipFamilyGuardKeepsSaltGitfsStructuredCarveOut(t *testing.T) {
	t.Parallel()

	if strings.Contains(guardedCandidatePredicateSQL, "salt_gitfs_remotes") {
		t.Fatal("candidate predicate must stay identical to the v2 partial-index predicate; structured Salt is admitted through the sidecar UNION ALL arm")
	}
	for _, want := range []string{
		"UNION ALL",
		"sidecar_keys.salt_gitfs_nonempty",
		"sidecar_keys.scope_id = $3",
		"sidecar_keys.generation_id = $4",
		"sidecar_keys.um_argocd_applications",
		"sidecar_keys.um_argocd_applicationsets",
	} {
		if !strings.Contains(guardedDeferredScopedQuery, want) {
			t.Fatalf("deferred scoped relationship query missing structured Salt sidecar fragment %q", want)
		}
	}
	if !strings.Contains(backfill.DeferredRelationshipFamilySidecarPredicateSQL, "ref.salt_gitfs_nonempty") {
		t.Fatal("sidecar predicate missing salt_gitfs_nonempty")
	}
	if !strings.Contains(backfill.DeferredRelationshipFamilySidecarPredicateSQL, "ref.um_argocd_applications") {
		t.Fatal("sidecar predicate missing um_argocd_applications")
	}
	if !strings.Contains(backfill.DeferredRelationshipFamilySidecarPredicateSQL, "ref.um_argocd_applicationsets") {
		t.Fatal("sidecar predicate missing um_argocd_applicationsets")
	}
	if strings.Contains(guardedCandidatePredicateSQL, "argocd_applications") {
		t.Fatal("candidate predicate must stay identical to the v2 partial-index predicate; structured ArgoCD is admitted through the sidecar UNION ALL arm")
	}
	if !strings.Contains(guardedPayloadFilterSQL, "fact.admitted_by_sidecar") {
		t.Fatal("payload-facts filter drops sidecar-admitted structured Salt facts")
	}
	if strings.Contains(guardedPayloadFilterSQL, "relationship_reference_candidate_keys") {
		t.Fatal("payload-facts filter re-probes relationship_reference_candidate_keys")
	}
}

func TestDeferredRelationshipFamilyGuardKeepsCrossplaneAndCloudFormationStructuredCarveOut(t *testing.T) {
	t.Parallel()

	for _, bucket := range []string{"crossplane_packages", "cloudformation_resources"} {
		if strings.Contains(guardedCandidatePredicateSQL, bucket) {
			t.Fatalf("candidate predicate must stay identical to the v2 partial-index predicate; structured %s is admitted through the sidecar UNION ALL arm", bucket)
		}
	}
	for _, want := range []string{
		"sidecar_keys.crossplane_packages_nonempty",
		"sidecar_keys.cloudformation_nonempty",
	} {
		if !strings.Contains(guardedDeferredScopedQuery, want) {
			t.Fatalf("deferred scoped relationship query missing structured Crossplane/CloudFormation sidecar fragment %q", want)
		}
	}
	if !strings.Contains(backfill.DeferredRelationshipFamilySidecarPredicateSQL, "ref.crossplane_packages_nonempty") {
		t.Fatal("sidecar predicate missing crossplane_packages_nonempty")
	}
	if !strings.Contains(backfill.DeferredRelationshipFamilySidecarPredicateSQL, "ref.cloudformation_nonempty") {
		t.Fatal("sidecar predicate missing cloudformation_nonempty")
	}
}

func TestRelationshipFamilyProofArgsBindKeyedAnchors(t *testing.T) {
	t.Parallel()

	params := backfill.DeferredScopedFactQueryParams{
		NonRepoIDLike:       []string{"%alias%"},
		RepoIDValues:        []string{"github.com/acme/app"},
		RepoIDReferenceKey:  []string{"github.com/acme/app"},
		NonRepoIDRawAnchors: []string{"alias"},
	}
	args := deferredRelationshipFamilyProofArgs(params, backfill.ScopeGenerationPartition{
		ScopeID:      "git-repository-scope:github.com/acme/app",
		GenerationID: "gen-1",
	})
	if len(args) != 8 {
		t.Fatalf("relationship-family proof args = %d, want 8 ($1..$8 including NonRepoIDRawAnchors)", len(args))
	}
}

func TestDeferredRelationshipFamilyGuardPathGatesSaltGitfsFallback(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		guardedPathSQL + ` ~ `,
		"~ '\\.ya?ml$'",
		"ya?ml$",
		"AND COALESCE",
	} {
		if !strings.Contains(guardedSaltMarkerSQL, want) {
			t.Fatalf("Salt gitfs fallback is not path-gated before content scan; missing %q", want)
		}
	}
	if strings.Contains(guardedSaltMarkerSQL, "~ '\\\\.ya?ml$'") {
		t.Fatal("Salt gitfs fallback escaped the YAML extension regex as a literal backslash path")
	}
}

func TestDeferredRelationshipFamilyGuardScopeFencesReferenceKeyArms(t *testing.T) {
	t.Parallel()

	// Three reference-key arms carry the partition fence (issue #10875 adds
	// the version-1 keyed_reference_keys CTE beside candidate_reference_keys
	// and the no-key-row fallback): every arm must fence ref rows by scope
	// and generation, so a versioned row from another partition can never
	// leak into this partition's match set. The keyed CTE fences with WHERE
	// (its first predicate); the other two arms fence with AND.
	if count := strings.Count(guardedDeferredScopedQuery, "ref.scope_id = $3"); count != 3 {
		t.Fatalf("reference-key arms should all three fence ref rows by scope; got %d matching fences", count)
	}
	if count := strings.Count(guardedDeferredScopedQuery, "ref.generation_id = $4"); count != 3 {
		t.Fatalf("reference-key arms should all three fence ref rows by generation; got %d matching fences", count)
	}
}

func TestDeferredRelationshipFamilyGuardDoesNotAdmitGenericContentFamilies(t *testing.T) {
	t.Parallel()

	for _, forbidden := range []string{
		"'php'",
		"pipfile",
		"package.json",
		"robots",
		"composer",
	} {
		if strings.Contains(strings.ToLower(guardedCandidatePredicateSQL), forbidden) {
			t.Fatalf("relationship-family predicate admits generic content family %q", forbidden)
		}
	}
}

func TestDeferredRelationshipFamilyGuardRetainedDBEvidenceEquivalence(t *testing.T) {
	dsn := dsnForRelationshipFamilyGuardProof(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	db := openDeferredHoistProofDB(t, dsn)
	catalog, _, err := backfill.LoadRepositoryCatalog(ctx, SQLDB{DB: db})
	if err != nil {
		t.Fatalf("load repository catalog: %v", err)
	}
	params, ok := backfill.BuildDeferredScopedFactQueryParams(catalog)
	if !ok {
		t.Fatal("expected retained DB catalog to produce usable deferred fact-load params")
	}

	for _, scopeID := range relationshipFamilyGuardProofScopes() {
		generationID := activeGenerationForProofScope(t, ctx, db, scopeID)

		startOld := time.Now()
		oldLoad := runPreRelationshipFamilyGuardDeferredScopedQuery(
			t, ctx, db, params, scopeID, generationID,
		)
		oldDuration := time.Since(startOld)

		startNew := time.Now()
		newLoad := runHoistedDeferredScopedQuery(t, ctx, db, params, scopeID, generationID)
		newDuration := time.Since(startNew)

		oldEvidence := relationships.DedupeEvidenceFacts(relationships.DiscoverEvidence(oldLoad, catalog))
		newEvidence := relationships.DedupeEvidenceFacts(relationships.DiscoverEvidence(newLoad, catalog))
		if !evidenceSetsEqual(oldEvidence, newEvidence) {
			t.Fatalf(
				"relationship-family guard evidence diverged for scope %s generation %s\nold_facts=%d new_facts=%d old_evidence=%d new_evidence=%d",
				scopeID,
				generationID,
				len(oldLoad),
				len(newLoad),
				len(oldEvidence),
				len(newEvidence),
			)
		}
		if len(newLoad) > len(oldLoad) {
			t.Fatalf("relationship-family guard increased loaded facts for scope %s: old=%d new=%d", scopeID, len(oldLoad), len(newLoad))
		}
		if scopeID == "git-repository-scope:repository:r_de3355a0" && newDuration >= oldDuration {
			t.Fatalf(
				"relationship-family guard preserved task777 evidence but did not improve load time: old=%s new=%s",
				oldDuration,
				newDuration,
			)
		}
		t.Logf(
			"relationship-family guard proof scope=%s generation=%s old_facts=%d new_facts=%d old_evidence=%d new_evidence=%d old_load=%s new_load=%s",
			scopeID,
			generationID,
			len(oldLoad),
			len(newLoad),
			len(oldEvidence),
			len(newEvidence),
			oldDuration,
			newDuration,
		)
	}
}

func TestDeferredRelationshipFamilyGuardRetainedDBWorstPartitionLoad(t *testing.T) {
	dsn := dsnForRelationshipFamilyGuardProof(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	db := openDeferredHoistProofDB(t, dsn)
	catalog, _, err := backfill.LoadRepositoryCatalog(ctx, SQLDB{DB: db})
	if err != nil {
		t.Fatalf("load repository catalog: %v", err)
	}
	params, ok := backfill.BuildDeferredScopedFactQueryParams(catalog)
	if !ok {
		t.Fatal("expected retained DB catalog to produce usable deferred fact-load params")
	}

	const task777Scope = "git-repository-scope:repository:r_de3355a0"
	generationID := activeGenerationForProofScope(t, ctx, db, task777Scope)
	start := time.Now()
	loaded := runHoistedDeferredScopedQuery(t, ctx, db, params, task777Scope, generationID)
	duration := time.Since(start)
	if len(loaded) != 0 {
		t.Fatalf("relationship-family guard loaded %d facts for task777, want 0", len(loaded))
	}
	if duration >= 30*time.Second {
		t.Fatalf("relationship-family guard task777 load took %s, want <30s", duration)
	}
	t.Logf(
		"relationship-family guard task777 load proof scope=%s generation=%s new_facts=%d new_load=%s",
		task777Scope,
		generationID,
		len(loaded),
		duration,
	)
}

func dsnForRelationshipFamilyGuardProof(t *testing.T) string {
	t.Helper()
	if dsn := os.Getenv("ESHU_RELATIONSHIP_FAMILY_PROOF_DSN"); dsn != "" {
		return dsn
	}
	if dsn := os.Getenv("ESHU_DEFERRED_PARTITION_PROOF_DSN"); dsn != "" {
		return dsn
	}
	if dsn := os.Getenv("ESHU_LATEST_GENERATION_PROOF_DSN"); dsn != "" {
		return dsn
	}
	t.Skip("set ESHU_RELATIONSHIP_FAMILY_PROOF_DSN (or ESHU_DEFERRED_PARTITION_PROOF_DSN / ESHU_LATEST_GENERATION_PROOF_DSN) to run the retained DB relationship-family guard proof")
	return ""
}

func relationshipFamilyGuardProofScopes() []string {
	raw := os.Getenv("ESHU_RELATIONSHIP_FAMILY_PROOF_SCOPES")
	if raw == "" {
		return []string{
			"git-repository-scope:repository:r_de3355a0",
			"git-repository-scope:repository:r_d393ab02",
			"git-repository-scope:repository:r_415c2ca3",
			"git-repository-scope:repository:r_d737ae8e",
		}
	}

	parts := strings.Split(raw, ",")
	scopes := make([]string, 0, len(parts))
	for _, part := range parts {
		scope := strings.TrimSpace(part)
		if scope != "" {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

func activeGenerationForProofScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
) string {
	t.Helper()

	var generation sql.NullString
	if err := db.QueryRowContext(
		ctx,
		"SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1",
		scopeID,
	).Scan(&generation); err != nil {
		t.Fatalf("load active generation for scope %s: %v", scopeID, err)
	}
	if !generation.Valid || strings.TrimSpace(generation.String) == "" {
		t.Fatalf("scope %s has no active_generation_id", scopeID)
	}
	return generation.String
}

func runPreRelationshipFamilyGuardDeferredScopedQuery(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	params backfill.DeferredScopedFactQueryParams,
	scopeID, generationID string,
) []facts.Envelope {
	t.Helper()

	preGuardQuery := strings.Replace(
		guardedDeferredScopedQuery,
		guardedPayloadFilterSQL,
		"",
		1,
	)
	if preGuardQuery == guardedDeferredScopedQuery {
		t.Fatal("failed to derive pre-relationship-family-guard query from production query")
	}

	ownRepoID := scopestore.RepoIDFromScopeID(scopeID)
	regex, ok := backfill.BuildDeferredRepoIDRegex([]string(params.RepoIDValues), ownRepoID)
	repoIDReferenceKeys := backfill.DeferredRepoIDReferenceKeys(params.RepoIDValues, params.RepoIDReferenceKey)
	var regexParam sql.NullString
	if ok {
		regexParam = sql.NullString{String: regex, Valid: true}
	}

	rows, err := db.QueryContext(
		ctx,
		preGuardQuery,
		params.NonRepoIDLike,
		params.RepoIDValues,
		scopeID,
		generationID,
		regexParam,
		ownRepoID,
		repoIDReferenceKeys,
		params.NonRepoIDRawAnchors,
	)
	if err != nil {
		t.Fatalf("query pre-relationship-family guard: %v", err)
	}
	return collectDeferredScopedRows(t, rows)
}
