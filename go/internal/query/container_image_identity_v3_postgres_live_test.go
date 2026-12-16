// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestContainerImageIdentityV3CanonicalReadPostgresLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the digest-v3 query proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(
		ctx,
		storagepostgres.MigrationSQL("container_image_identity_strength_precedence"),
	); err != nil {
		t.Fatalf("apply identity-strength precedence migration: %v", err)
	}

	scopes := []string{"repository:v3-query-a", "repository:v3-query-b"}
	cleanupContainerImageIdentityV3QueryScopes(t, ctx, db, scopes)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupContainerImageIdentityV3QueryScopes(t, cleanupCtx, db, scopes)
	})

	digest := "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	seedContainerImageIdentityV3QueryScope(t, ctx, db, scopes[0], "generation:v3-query-a", "repository:example-a", digest, "01")
	seedContainerImageIdentityV3QueryScope(t, ctx, db, scopes[1], "generation:v3-query-b", "repository:example-b", digest, "02")
	if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_supports (
    set_id, digest, support_id, image_ref, repository_id, outcome,
    identity_strength, canonical_writes, source_repository_ids, source_layers,
    evidence_fact_ids
) VALUES (
    decode(repeat('02', 32), 'hex'), $1, decode(repeat('03', 32), 'hex'),
    'registry.example.com/team/sidecar@' || $1::text,
    'registry.example.com/team/sidecar', 'exact_digest', 'explicit_digest', 1,
    ARRAY['repository:example-b']::text[],
    ARRAY['observed_resource', 'source_declaration']::text[],
    ARRAY['aws-image-reference', 'oci-manifest']::text[]
)
`, digest); err != nil {
		t.Fatalf("seed second repository support: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE container_image_identity_support_sets
SET support_count = 2
WHERE set_id = decode(repeat('02', 32), 'hex')
`); err != nil {
		t.Fatalf("update second support-set count: %v", err)
	}

	store := NewPostgresContainerImageIdentityStore(db)
	rows, err := store.ListContainerImageIdentities(ctx, ContainerImageIdentityFilter{
		Digest: digest,
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("list canonical identities: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("canonical identity rows = %d, want 1", len(rows))
	}
	if got, want := strings.Join(rows[0].SourceRepositoryIDs, ","), "repository:example-a,repository:example-b"; got != want {
		t.Fatalf("folded source repositories = %q, want %q", got, want)
	}
	if got, want := rows[0].IdentityStrength, "explicit_digest"; got != want {
		t.Fatalf("folded identity strength = %q, want %q", got, want)
	}
	if got, want := strings.Join(rows[0].EvidenceFactIDs, ","), "aws-image-reference,ci-artifact,oci-manifest"; got != want {
		t.Fatalf("folded evidence facts = %q, want %q", got, want)
	}

	var payloadBytes []byte
	if err := db.QueryRowContext(
		ctx,
		listContainerImageIdentitiesQuery,
		digest, "", "", "", "", "", 10, []string{}, []string{}, []string{},
	).Scan(new(string), new(string), &payloadBytes); err != nil {
		t.Fatalf("read canonical winner payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		t.Fatalf("decode canonical winner payload: %v", err)
	}
	if got := StringVal(payload, "scope_id"); got != scopes[0] {
		t.Fatalf("canonical winner scope = %q, want %q", got, scopes[0])
	}
	if got := StringVal(payload, "repository_id"); got != "registry.example.com/team/app" {
		t.Fatalf("canonical winner repository = %q, want app metadata", got)
	}
	if got := StringVal(payload, "identity_strength"); got != "explicit_digest" {
		t.Fatalf("canonical list identity strength = %q, want explicit_digest", got)
	}

	var functionPayloadBytes []byte
	if err := db.QueryRowContext(ctx, `
SELECT payload
FROM container_image_identity_current_facts_for(
    ARRAY[$1]::text[], '{}'::text[], '{}'::text[], '{}'::text[], '{}'::text[], '', 10
)
`, digest).Scan(&functionPayloadBytes); err != nil {
		t.Fatalf("read deployed canonical identity: %v", err)
	}
	var functionPayload map[string]any
	if err := json.Unmarshal(functionPayloadBytes, &functionPayload); err != nil {
		t.Fatalf("decode deployed canonical identity: %v", err)
	}
	if got := StringVal(functionPayload, "identity_strength"); got != "explicit_digest" {
		t.Fatalf("deployed identity strength = %q, want explicit_digest", got)
	}
	if got := StringVal(functionPayload, "scope_id"); got != scopes[0] {
		t.Fatalf("deployed canonical winner scope = %q, want %q", got, scopes[0])
	}
	if got := StringVal(functionPayload, "repository_id"); got != "registry.example.com/team/app" {
		t.Fatalf("deployed canonical winner repository = %q, want app metadata", got)
	}
	if got, want := strings.Join(StringSliceVal(functionPayload, "evidence_fact_ids"), ","), "aws-image-reference,ci-artifact,oci-manifest"; got != want {
		t.Fatalf("deployed evidence facts = %q, want %q", got, want)
	}

	authorized, err := store.ListContainerImageIdentities(ctx, ContainerImageIdentityFilter{
		Digest:                     digest,
		Limit:                      10,
		AllowedSourceRepositoryIDs: []string{"repository:example-a"},
	})
	if err != nil {
		t.Fatalf("list authorized canonical identities: %v", err)
	}
	if len(authorized) != 1 || strings.Join(authorized[0].SourceRepositoryIDs, ",") != "repository:example-a" {
		t.Fatalf("authorized identity leaked another scope: %+v", authorized)
	}
	if got, want := authorized[0].IdentityStrength, "artifact_digest_with_registry_observation"; got != want {
		t.Fatalf("authorized identity strength = %q, want %q without unauthorized runtime evidence", got, want)
	}
	if got, want := strings.Join(authorized[0].EvidenceFactIDs, ","), "ci-artifact,oci-manifest"; got != want {
		t.Fatalf("authorized evidence facts = %q, want %q", got, want)
	}

	aggregates := NewPostgresContainerImageIdentityAggregateStore(db)
	count, err := aggregates.CountContainerImageIdentities(ctx, ContainerImageIdentityAggregateFilter{Digest: digest})
	if err != nil {
		t.Fatalf("count canonical identities: %v", err)
	}
	if count.TotalIdentities != 1 {
		t.Fatalf("canonical total = %d, want 1", count.TotalIdentities)
	}
	if got, want := count.ByIdentityStrength["explicit_digest"], 1; got != want {
		t.Fatalf("canonical explicit-digest count = %d, want %d", got, want)
	}
	inventory, err := aggregates.ContainerImageIdentityInventory(
		ctx,
		ContainerImageIdentityAggregateFilter{Digest: digest},
		ContainerImageIdentityInventoryByRepository,
		10,
		0,
	)
	if err != nil {
		t.Fatalf("inventory canonical identities: %v", err)
	}
	if len(inventory) != 2 || inventory[0].Count != 1 || inventory[1].Count != 1 {
		t.Fatalf("repository inventory = %+v, want one digest in each of two repositories", inventory)
	}
	values := map[string]bool{inventory[0].Value: true, inventory[1].Value: true}
	if !values["registry.example.com/team/app"] || !values["registry.example.com/team/sidecar"] {
		t.Fatalf("repository inventory values = %+v", inventory)
	}
}

// TestContainerAndSBOMBatchPredicatesPostgresLive exercises the #12439
// batch and missing-evidence predicates against real Postgres types and
// operators: container digest/repo sets ($9/$10), SBOM subject-digest and
// repository sets ($13/$14), and the active_attachments repository,
// workload, and service pushdown ($2/$3/$4). The repository pushdown is
// proven by attribution: the attachment fact names only example-a, so an
// example-b read of the same image digest must report
// image_to_sbom_evidence_missing while an example-a read must not.
func TestContainerAndSBOMBatchPredicatesPostgresLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the batch predicate proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(
		ctx,
		storagepostgres.MigrationSQL("container_image_identity_strength_precedence"),
	); err != nil {
		t.Fatalf("apply identity-strength precedence migration: %v", err)
	}

	scopes := []string{"repository:v3-query-a", "repository:v3-query-b"}
	cleanupContainerImageIdentityV3QueryScopes(t, ctx, db, scopes)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := db.ExecContext(cleanupCtx,
			`DELETE FROM fact_records WHERE fact_id = 'batch-att-1'`); err != nil {
			t.Fatalf("clean batch attachment fact: %v", err)
		}
		cleanupContainerImageIdentityV3QueryScopes(t, cleanupCtx, db, scopes)
	})

	digest := "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	absentDigest := "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	seedContainerImageIdentityV3QueryScope(t, ctx, db, scopes[0], "generation:v3-query-a", "repository:example-a", digest, "11")
	seedContainerImageIdentityV3QueryScope(t, ctx, db, scopes[1], "generation:v3-query-b", "repository:example-b", digest, "12")
	if _, err := db.ExecContext(ctx, `
UPDATE container_image_identity_supports
SET workload_ids = ARRAY['workload:batch-1']::text[],
    service_ids = ARRAY['service:batch-1']::text[]
WHERE digest = $1
`, digest); err != nil {
		t.Fatalf("seed support workload/service ids: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, source_confidence, observed_at, ingested_at,
    is_tombstone, payload, domain_family
) VALUES (
    'batch-att-1', $1, 'generation:v3-query-a',
    'reducer_sbom_attestation_attachment', 'batch-att-1', 'reducer', 'batch-att-1',
    'inferred', clock_timestamp(), clock_timestamp(), FALSE,
    jsonb_build_object(
        'subject_digest', $2::text, 'document_id', 'doc-batch-1',
        'attachment_status', 'attached_verified',
        'repository_ids', jsonb_build_array('repository:example-a'),
        'workload_ids', jsonb_build_array('workload:batch-1'),
        'service_ids', jsonb_build_array('service:batch-1')
    ), fact_domain_family('reducer_sbom_attestation_attachment')
)
`, scopes[0], digest); err != nil {
		t.Fatalf("seed batch attachment fact: %v", err)
	}

	containers := NewPostgresContainerImageIdentityStore(db)
	byDigests, err := containers.ListContainerImageIdentities(ctx, ContainerImageIdentityFilter{
		Digests: []string{digest, absentDigest},
		Limit:   20,
	})
	if err != nil {
		t.Fatalf("list by digest set ($9): %v", err)
	}
	if len(byDigests) != 1 || byDigests[0].Digest != digest {
		t.Fatalf("digest-set rows = %+v, want the one seeded digest", byDigests)
	}
	byRepos, err := containers.ListContainerImageIdentities(ctx, ContainerImageIdentityFilter{
		SourceRepositoryIDs: []string{"repository:example-a", "repository:absent"},
		Limit:               20,
	})
	if err != nil {
		t.Fatalf("list by source-repo set ($10): %v", err)
	}
	if len(byRepos) != 1 || byRepos[0].Digest != digest {
		t.Fatalf("source-repo-set rows = %+v, want the seeded digest", byRepos)
	}
	noRepos, err := containers.ListContainerImageIdentities(ctx, ContainerImageIdentityFilter{
		SourceRepositoryIDs: []string{"repository:absent"},
		Limit:               20,
	})
	if err != nil {
		t.Fatalf("list by absent source-repo set ($10): %v", err)
	}
	if len(noRepos) != 0 {
		t.Fatalf("absent source-repo-set rows = %+v, want none", noRepos)
	}

	sboms := NewPostgresSBOMAttestationAttachmentStore(db)
	bySubject, err := sboms.ListSBOMAttestationAttachments(ctx, SBOMAttestationAttachmentFilter{
		SubjectDigests:      []string{digest, absentDigest},
		Limit:               20,
		SkipMissingEvidence: true,
	})
	if err != nil {
		t.Fatalf("list by subject-digest set ($13): %v", err)
	}
	if len(bySubject.Attachments) != 1 || bySubject.Attachments[0].AttachmentID != "batch-att-1" {
		t.Fatalf("subject-set attachments = %+v, want batch-att-1", bySubject.Attachments)
	}
	if len(bySubject.MissingEvidence) != 0 {
		t.Fatalf("SkipMissingEvidence page carries probe output: %v", bySubject.MissingEvidence)
	}
	byRepoSet, err := sboms.ListSBOMAttestationAttachments(ctx, SBOMAttestationAttachmentFilter{
		RepositoryIDs:       []string{"repository:example-a", "repository:absent"},
		Limit:               20,
		SkipMissingEvidence: true,
	})
	if err != nil {
		t.Fatalf("list by repository set ($14): %v", err)
	}
	if len(byRepoSet.Attachments) != 1 {
		t.Fatalf("repository-set attachments = %+v, want batch-att-1", byRepoSet.Attachments)
	}
	noRepoSet, err := sboms.ListSBOMAttestationAttachments(ctx, SBOMAttestationAttachmentFilter{
		RepositoryIDs:       []string{"repository:absent"},
		Limit:               20,
		SkipMissingEvidence: true,
	})
	if err != nil {
		t.Fatalf("list by absent repository set ($14): %v", err)
	}
	if len(noRepoSet.Attachments) != 0 {
		t.Fatalf("absent repository-set attachments = %+v, want none", noRepoSet.Attachments)
	}

	missingFor := func(filter SBOMAttestationAttachmentFilter) []string {
		t.Helper()
		filter.Limit = 5
		page, err := sboms.ListSBOMAttestationAttachments(ctx, filter)
		if err != nil {
			t.Fatalf("missing-evidence read %+v: %v", filter, err)
		}
		return page.MissingEvidence
	}
	if got := missingFor(SBOMAttestationAttachmentFilter{RepositoryID: "repository:example-a"}); slicesContains(got, "image_to_sbom_evidence_missing") {
		t.Fatalf("example-a missing evidence = %v, want no image_to_sbom_evidence_missing", got)
	}
	if got := missingFor(SBOMAttestationAttachmentFilter{RepositoryID: "repository:example-b"}); !slicesContains(got, "image_to_sbom_evidence_missing") {
		t.Fatalf("example-b missing evidence = %v, want image_to_sbom_evidence_missing from $2 pushdown", got)
	}
	if got := missingFor(SBOMAttestationAttachmentFilter{WorkloadID: "workload:batch-1"}); len(got) != 0 {
		t.Fatalf("workload missing evidence = %v, want none with $3 attribution present", got)
	}
	if got := missingFor(SBOMAttestationAttachmentFilter{ServiceID: "service:batch-1"}); len(got) != 0 {
		t.Fatalf("service missing evidence = %v, want none with $4 attribution present", got)
	}
}

func slicesContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func seedContainerImageIdentityV3QueryScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
	sourceRepositoryID string,
	digest string,
	setByte string,
) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin v3 query scope %s: %v", scopeID, err)
	}
	defer func() { _ = tx.Rollback() }()
	statements := []struct {
		query string
		args  []any
	}{
		{query: `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'repository', 'git', $1, 'git', $1, clock_timestamp(), clock_timestamp(), 'active', '{}'::jsonb)
`, args: []any{scopeID}},
		{query: `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
) VALUES ($2, $1, 'test', clock_timestamp(), clock_timestamp(), 'active', '{}'::jsonb)
`, args: []any{scopeID, generationID}},
		{query: `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, args: []any{scopeID, generationID}},
		{query: `
INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
VALUES (decode(repeat($2, 32), 'hex'), $1, decode(repeat($2, 32), 'hex'), 1)
`, args: []any{scopeID, setByte}},
		{query: `
INSERT INTO container_image_identity_supports (
    set_id, digest, support_id, image_ref, repository_id, outcome,
    identity_strength, canonical_writes, source_repository_ids, source_layers,
    evidence_fact_ids
) VALUES (
    decode(repeat($3, 32), 'hex'), $2, decode(repeat($3, 32), 'hex'),
    'registry.example.com/team/app@' || $2::text,
    'registry.example.com/team/app', 'exact_digest',
    'artifact_digest_with_registry_observation', 1,
    ARRAY[$1]::text[], ARRAY['observed_resource', 'source_declaration']::text[],
    ARRAY['ci-artifact', 'oci-manifest']::text[]
)
`, args: []any{sourceRepositoryID, digest, setByte}},
		{query: `
UPDATE container_image_identity_scope_state
SET active_set_id = decode(repeat($3, 32), 'hex'),
    last_set_id = decode(repeat($3, 32), 'hex'),
    last_set_hash = decode(repeat($3, 32), 'hex'),
    source_system = 'git', collector_kind = 'git', source_confidence = 'inferred',
    source_fact_key = 'intent:v3-query', observed_at = clock_timestamp(), ingested_at = clock_timestamp()
WHERE scope_id = $1 AND active_generation_id = $2
`, args: []any{scopeID, generationID, setByte}},
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatalf("seed v3 query scope %s: %v", scopeID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit v3 query scope %s: %v", scopeID, err)
	}
}

func cleanupContainerImageIdentityV3QueryScopes(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopes []string,
) {
	t.Helper()
	if _, err := db.ExecContext(
		ctx,
		`DELETE FROM ingestion_scopes WHERE scope_id = ANY($1::text[])`,
		scopes,
	); err != nil {
		t.Fatalf("clean v3 query scopes: %v", err)
	}
}
