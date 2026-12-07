// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	tfcatalogquery "github.com/eshu-hq/eshu/go/internal/query/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openTerraformCatalogProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_TERRAFORM_CATALOG_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_TERRAFORM_CATALOG_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget terraform catalog proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecLive(ctx context.Context, t *testing.T, db *sql.DB, label, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func seedScopeGen(ctx context.Context, t *testing.T, db *sql.DB, scopeID, scopeKind, sourceSystem, activeGenID string, gens map[string]string, now time.Time) {
	t.Helper()
	mustExecLive(ctx, t, db, "seed scope "+scopeID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, $2, $3, $1, $3, $1, $4, $4, 'active', $5, '{}'::jsonb)`,
		scopeID, scopeKind, sourceSystem, now, activeGenID)
	for genID, status := range gens {
		var supersededAt any
		genTS := now
		if status == "superseded" {
			older := now.Add(-48 * time.Hour)
			supersededAt = older
			genTS = older
		}
		mustExecLive(ctx, t, db, "seed gen "+genID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, superseded_at, status, payload)
VALUES ($1, $2, 'sync', $3, $4, $4, $4, $5, $6, '{}'::jsonb)`,
			genID, scopeID, "sha-"+genID, genTS, supersededAt, status)
	}
}

func liveIntPtr(v int) *int { return &v }

func TestTerraformCatalogLiveEndToEndVersionSkewAndGrants(t *testing.T) {
	ctx, sqlDB := openTerraformCatalogProofDB(t)
	now := time.Now().UTC()

	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{Capability: tfcatalogquery.ProvidersCapability, Support: tfcatalogquery.ProvidersSupport()},
		querycontract.CapabilityRegistration{Capability: tfcatalogquery.ModulesCapability, Support: tfcatalogquery.ModulesSupport()},
	)

	// Tenant A repo (active gen-a2, superseded gen-a1) + Tenant B repo + State scope owned by repo-a.
	seedScopeGen(ctx, t, sqlDB, "git:repo-a", "repository", "git", "gen-a2", map[string]string{"gen-a1": "superseded", "gen-a2": "active"}, now)
	seedScopeGen(ctx, t, sqlDB, "git:repo-b", "repository", "git", "gen-b1", map[string]string{"gen-b1": "active"}, now)
	seedScopeGen(ctx, t, sqlDB, "state_snapshot:s3:hash-a", "state_snapshot", "terraform_state", "gen-s1", map[string]string{"gen-s1": "active"}, now)

	writer := terraformcatalog.NewWriter(postgres.SQLDB{DB: sqlDB})

	// Superseded gen-a1 rows (both provider and module) MUST never leak into reads.
	if err := writer.ReplaceScopeGeneration(ctx, "git:repo-a", "gen-a1", []terraformcatalog.ProviderDeclarationRow{{
		RepoID: "repo-a", RelativePath: ".terraform.lock.hcl", LineNumber: 1,
		ProviderName: "aws", ProviderSource: "registry.terraform.io/hashicorp/aws",
		SourceKind: terraformcatalog.ProviderSourceKindLockfile, RawVersion: "3.0.0",
		SpecKind: terraformcatalog.SpecKindExact, VersionMajor: liveIntPtr(3), VersionMinor: liveIntPtr(0), VersionPatch: liveIntPtr(0),
	}}, []terraformcatalog.ModuleDeclarationRow{{
		RepoID: "repo-a", RelativePath: "main.tf", LineNumber: 1,
		ModuleName: "legacy_vpc", Source: "terraform-aws-modules/vpc/aws",
		NormalizedSource: "terraform-aws-modules/vpc/aws", SourceKind: terraformcatalog.ModuleSourceKindRegistry,
		RawVersion: "3.0.0", SpecKind: terraformcatalog.SpecKindExact,
		VersionMajor: liveIntPtr(3), VersionMinor: liveIntPtr(0), VersionPatch: liveIntPtr(0),
	}}); err != nil {
		t.Fatalf("write superseded gen-a1: %v", err)
	}

	// Active gen-a2 rows: exact 4.67.0 lockfile, range ~> 5.0 required_providers, unresolved expression, and modules.
	genA2Providers := []terraformcatalog.ProviderDeclarationRow{
		{
			RepoID: "repo-a", RelativePath: ".terraform.lock.hcl", LineNumber: 1,
			ProviderName: "aws", ProviderSource: "registry.terraform.io/hashicorp/aws",
			SourceKind: terraformcatalog.ProviderSourceKindLockfile, RawVersion: "4.67.0", Constraints: "~> 4.0",
			SpecKind: terraformcatalog.SpecKindExact, VersionMajor: liveIntPtr(4), VersionMinor: liveIntPtr(67), VersionPatch: liveIntPtr(0), HashCount: 2,
		},
		{
			RepoID: "repo-a", RelativePath: "versions.tf", LineNumber: 1,
			ProviderName: "aws", ProviderSource: "registry.terraform.io/hashicorp/aws",
			SourceKind: terraformcatalog.ProviderSourceKindRequiredProviders, RawVersion: "~> 5.0", Constraints: "~> 5.0",
			SpecKind: terraformcatalog.SpecKindRange,
		},
		{
			RepoID: "repo-a", RelativePath: "versions.tf", LineNumber: 1,
			ProviderName: "random", ProviderSource: "registry.terraform.io/hashicorp/random",
			SourceKind: terraformcatalog.ProviderSourceKindRequiredProviders, RawVersion: "${var.rand_ver}", Constraints: "${var.rand_ver}",
			SpecKind: terraformcatalog.SpecKindUnresolved,
		},
	}
	genA2Modules := []terraformcatalog.ModuleDeclarationRow{
		{
			RepoID: "repo-a", RelativePath: "main.tf", LineNumber: 10,
			ModuleName: "net", Source: "git::https://github.com/acme/tf-net.git?ref=v1.4.0",
			NormalizedSource: "github.com/acme/tf-net", SourceKind: terraformcatalog.ModuleSourceKindGit,
			RawVersion: "v1.4.0", SpecKind: terraformcatalog.SpecKindExact,
			VersionMajor: liveIntPtr(1), VersionMinor: liveIntPtr(4), VersionPatch: liveIntPtr(0),
		},
		{
			RepoID: "repo-a", RelativePath: "main.tf", LineNumber: 20,
			ModuleName: "vpc", Source: "terraform-aws-modules/vpc/aws",
			NormalizedSource: "terraform-aws-modules/vpc/aws", SourceKind: terraformcatalog.ModuleSourceKindRegistry,
			RawVersion: "5.5.0", SpecKind: terraformcatalog.SpecKindExact,
			VersionMajor: liveIntPtr(5), VersionMinor: liveIntPtr(5), VersionPatch: liveIntPtr(0),
		},
	}
	// Run twice to prove transactional retry idempotency.
	for attempt := 0; attempt < 2; attempt++ {
		if err := writer.ReplaceScopeGeneration(ctx, "git:repo-a", "gen-a2", genA2Providers, genA2Modules); err != nil {
			t.Fatalf("ReplaceScopeGeneration(gen-a2, attempt=%d): %v", attempt, err)
		}
	}

	// Tenant B rows (must stay isolated from tenant A).
	if err := writer.ReplaceScopeGeneration(ctx, "git:repo-b", "gen-b1", []terraformcatalog.ProviderDeclarationRow{{
		RepoID: "repo-b", RelativePath: ".terraform.lock.hcl", LineNumber: 1,
		ProviderName: "aws", ProviderSource: "registry.terraform.io/hashicorp/aws",
		SourceKind: terraformcatalog.ProviderSourceKindLockfile, RawVersion: "5.80.0",
		SpecKind: terraformcatalog.SpecKindExact, VersionMajor: liveIntPtr(5), VersionMinor: liveIntPtr(80), VersionPatch: liveIntPtr(0),
	}}, []terraformcatalog.ModuleDeclarationRow{{
		RepoID: "repo-b", RelativePath: "main.tf", LineNumber: 5,
		ModuleName: "vpc", Source: "terraform-aws-modules/vpc/aws",
		NormalizedSource: "terraform-aws-modules/vpc/aws", SourceKind: terraformcatalog.ModuleSourceKindRegistry,
		RawVersion: "5.9.0", SpecKind: terraformcatalog.SpecKindExact,
		VersionMajor: liveIntPtr(5), VersionMinor: liveIntPtr(9), VersionPatch: liveIntPtr(0),
	}}); err != nil {
		t.Fatalf("write gen-b1: %v", err)
	}

	// Applied state provider binding attributed to repo-a.
	if err := writer.ReplaceScopeGeneration(ctx, "state_snapshot:s3:hash-a", "gen-s1", []terraformcatalog.ProviderDeclarationRow{{
		RepoID: "repo-a", RelativePath: "", LineNumber: 0,
		ProviderName: "aws", ProviderSource: "registry.terraform.io/hashicorp/aws",
		SourceKind: terraformcatalog.ProviderSourceKindAppliedState, RawVersion: "",
		SpecKind: terraformcatalog.SpecKindUnresolved,
	}}, nil); err != nil {
		t.Fatalf("write state gen-s1: %v", err)
	}

	// Seed active USES_MODULE resolved_relationships for repo-a -> repo-internal-net.
	mustExecLive(ctx, t, sqlDB, "seed active relationship generation", `
INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
VALUES ('rel-gen-active', 'global', 'active', $1, $1)`, now)
	detailsJSON, _ := json.Marshal(map[string]any{
		"evidence_preview": []map[string]any{{
			"kind": "terraform_module_source",
			"details": map[string]any{
				"module_name": "net",
				"source_ref":  "git::https://github.com/acme/tf-net.git?ref=v1.4.0",
				"file_path":   "main.tf",
			},
		}},
	})
	mustExecLive(ctx, t, sqlDB, "seed USES_MODULE resolved relationship", `
INSERT INTO resolved_relationships (resolved_id, generation_id, source_repo_id, target_repo_id, relationship_type, confidence, evidence_count, rationale, resolution_source, details)
VALUES ('rr-1', 'rel-gen-active', 'repo-a', 'repo-internal-net', 'USES_MODULE', 0.95, 1, 'module source matches internal repo', 'inferred', $1::jsonb)`, string(detailsJSON))

	// Drive real HTTP handler over real Postgres ReadStore.
	readStore := postgres.NewSQLReadStore(sqlDB)
	handler := &tfcatalogquery.Handler{
		Store:   tfcatalogquery.NewPostgresStoreWithReadStore(readStore),
		Profile: querycontract.ProfileProduction,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// 1. Version skew query (major_below=5 on hashicorp/aws): returns ONLY repo-a 4.67.0 (NOT superseded 3.0.0, NOT repo-b 5.80.0), and excludes range + applied_state!
	req := httptest.NewRequest(http.MethodGet, "/api/v0/terraform/providers?provider_source=hashicorp/aws&major_below=5", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("providers skew status=%d body=%s", rec.Code, rec.Body.String())
	}
	var provResp struct {
		Data struct {
			Providers []terraformcatalog.ProviderDeclarationRow `json:"providers"`
			Excluded  terraformcatalog.ExcludedSummary          `json:"excluded_from_comparison"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &provResp); err != nil {
		t.Fatalf("unmarshal providers: %v", err)
	}
	if len(provResp.Data.Providers) != 1 || provResp.Data.Providers[0].RawVersion != "4.67.0" {
		t.Fatalf("providers skew rows = %+v, want only 4.67.0", provResp.Data.Providers)
	}
	if provResp.Data.Excluded.Total != 2 || provResp.Data.Excluded.BySpecKind["range"] != 1 || provResp.Data.Excluded.BySpecKind["unresolved"] != 1 {
		t.Fatalf("excluded = %+v, want total=2 (range=1, unresolved=1)", provResp.Data.Excluded)
	}

	// 2. Scoped tenant grant isolation + internal resolved_repo_id redaction on /api/v0/terraform/modules.
	modReqScoped := httptest.NewRequest(http.MethodGet, "/api/v0/terraform/modules", nil)
	modReqScoped.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	modReqScoped = modReqScoped.WithContext(auth.ContextWithAuthContext(modReqScoped.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-a"},
	}))
	modRecScoped := httptest.NewRecorder()
	mux.ServeHTTP(modRecScoped, modReqScoped)
	if modRecScoped.Code != http.StatusOK {
		t.Fatalf("scoped modules status=%d body=%s", modRecScoped.Code, modRecScoped.Body.String())
	}
	var modScopedResp struct {
		Data struct {
			Modules []terraformcatalog.ModuleDeclarationRow `json:"modules"`
		} `json:"data"`
	}
	if err := json.Unmarshal(modRecScoped.Body.Bytes(), &modScopedResp); err != nil {
		t.Fatalf("unmarshal scoped modules: %v", err)
	}
	if len(modScopedResp.Data.Modules) != 2 {
		t.Fatalf("scoped modules count = %d, want 2 (only repo-a, zero repo-b leakage)", len(modScopedResp.Data.Modules))
	}
	for _, m := range modScopedResp.Data.Modules {
		if m.RepoID != "repo-a" {
			t.Fatalf("tenant leak: saw repo_id=%q under repo-a grant", m.RepoID)
		}
		if m.ResolvedRepoID != "" {
			t.Fatalf("redaction breach: ungranted resolved_repo_id=%q leaked for module %q", m.ResolvedRepoID, m.ModuleName)
		}
	}

	// 3. With repo-internal-net ALSO granted, resolved_repo_id populates!
	modReqBoth := httptest.NewRequest(http.MethodGet, "/api/v0/terraform/modules?source=github.com/acme/tf-net", nil)
	modReqBoth.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	modReqBoth = modReqBoth.WithContext(auth.ContextWithAuthContext(modReqBoth.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-a", "repo-internal-net"},
	}))
	modRecBoth := httptest.NewRecorder()
	mux.ServeHTTP(modRecBoth, modReqBoth)
	var modBothResp struct {
		Data struct {
			Modules []terraformcatalog.ModuleDeclarationRow `json:"modules"`
		} `json:"data"`
	}
	if err := json.Unmarshal(modRecBoth.Body.Bytes(), &modBothResp); err != nil {
		t.Fatalf("unmarshal granted modules: %v", err)
	}
	if len(modBothResp.Data.Modules) != 1 || modBothResp.Data.Modules[0].ResolvedRepoID != "repo-internal-net" {
		t.Fatalf("granted modules = %+v, want resolved_repo_id=repo-internal-net", modBothResp.Data.Modules)
	}

	// 3b. Grouped group_by=source and group_by=source_version populate resolved_repo_id when granted and redact when ungranted.
	for _, gb := range []string{terraformcatalog.GroupBySource, terraformcatalog.GroupBySourceVersion} {
		reqGranted := httptest.NewRequest(http.MethodGet, "/api/v0/terraform/modules?source=github.com/acme/tf-net&group_by="+gb, nil)
		reqGranted.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		reqGranted = reqGranted.WithContext(auth.ContextWithAuthContext(reqGranted.Context(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-a", "repo-internal-net"},
		}))
		recGranted := httptest.NewRecorder()
		mux.ServeHTTP(recGranted, reqGranted)
		if recGranted.Code != http.StatusOK {
			t.Fatalf("grouped(%s) granted status=%d body=%s", gb, recGranted.Code, recGranted.Body.String())
		}
		var groupedGranted struct {
			Data struct {
				Groups []terraformcatalog.ModuleGroupRow `json:"groups"`
			} `json:"data"`
		}
		if err := json.Unmarshal(recGranted.Body.Bytes(), &groupedGranted); err != nil {
			t.Fatalf("unmarshal grouped(%s) granted: %v", gb, err)
		}
		if len(groupedGranted.Data.Groups) != 1 || groupedGranted.Data.Groups[0].ResolvedRepoID != "repo-internal-net" {
			t.Fatalf("grouped(%s) granted = %+v, want resolved_repo_id=repo-internal-net", gb, groupedGranted.Data.Groups)
		}

		reqRedacted := httptest.NewRequest(http.MethodGet, "/api/v0/terraform/modules?source=github.com/acme/tf-net&group_by="+gb, nil)
		reqRedacted.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		reqRedacted = reqRedacted.WithContext(auth.ContextWithAuthContext(reqRedacted.Context(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-a"},
		}))
		recRedacted := httptest.NewRecorder()
		mux.ServeHTTP(recRedacted, reqRedacted)
		if recRedacted.Code != http.StatusOK {
			t.Fatalf("grouped(%s) redacted status=%d body=%s", gb, recRedacted.Code, recRedacted.Body.String())
		}
		var groupedRedacted struct {
			Data struct {
				Groups []terraformcatalog.ModuleGroupRow `json:"groups"`
			} `json:"data"`
		}
		if err := json.Unmarshal(recRedacted.Body.Bytes(), &groupedRedacted); err != nil {
			t.Fatalf("unmarshal grouped(%s) redacted: %v", gb, err)
		}
		if len(groupedRedacted.Data.Groups) != 1 || groupedRedacted.Data.Groups[0].ResolvedRepoID != "" {
			t.Fatalf("grouped(%s) redacted = %+v, want empty resolved_repo_id", gb, groupedRedacted.Data.Groups)
		}
	}

	// 4. Verify ON DELETE CASCADE removes declarations when ingestion_scopes row is deleted.
	mustExecLive(ctx, t, sqlDB, "delete repo-b scope", `DELETE FROM ingestion_scopes WHERE scope_id = 'git:repo-b'`)
	var remaining int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terraform_provider_declarations WHERE scope_id = 'git:repo-b'`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining repo-b providers: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("ON DELETE CASCADE left %d provider rows for git:repo-b", remaining)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terraform_module_declarations WHERE scope_id = 'git:repo-b'`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining repo-b modules: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("ON DELETE CASCADE left %d module rows for git:repo-b", remaining)
	}

	// 5. Run real GenerationRetentionStore.PruneSupersededGenerations on superseded
	// gen-a1 (keeping gen-a2 active): explicit indexed deletes must remove gen-a1
	// rows from BOTH catalog tables while leaving active gen-a2 rows intact.
	var preGenA1Providers, preGenA1Modules int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terraform_provider_declarations WHERE generation_id = 'gen-a1'`).Scan(&preGenA1Providers); err != nil {
		t.Fatalf("count pre-prune gen-a1 providers: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terraform_module_declarations WHERE generation_id = 'gen-a1'`).Scan(&preGenA1Modules); err != nil {
		t.Fatalf("count pre-prune gen-a1 modules: %v", err)
	}
	if preGenA1Providers != 1 || preGenA1Modules != 1 {
		t.Fatalf("pre-prune gen-a1 counts = (%d, %d), want (1, 1)", preGenA1Providers, preGenA1Modules)
	}
	retentionStore := postgres.NewGenerationRetentionStore(postgres.SQLDB{DB: sqlDB})
	retentionResult, err := retentionStore.PruneSupersededGenerations(ctx, postgres.GenerationRetentionPolicy{
		MinSupersededGenerations: 0,
		MaxSupersededAge:         time.Hour,
		HardMaxSupersededAge:     90 * 24 * time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            1000,
		PolicyScope:              "global",
		PolicyRevision:           "terraform-catalog-live",
	})
	if err != nil {
		t.Fatalf("PruneSupersededGenerations(gen-a1): %v", err)
	}
	if retentionResult.GenerationsPruned < 1 {
		t.Fatalf("GenerationsPruned = %d, want >= 1", retentionResult.GenerationsPruned)
	}
	if retentionResult.RowsPruned["terraform_provider_declarations"] <= 0 {
		t.Fatalf("RowsPruned[terraform_provider_declarations] = %d, want > 0", retentionResult.RowsPruned["terraform_provider_declarations"])
	}
	if retentionResult.RowsPruned["terraform_module_declarations"] <= 0 {
		t.Fatalf("RowsPruned[terraform_module_declarations] = %d, want > 0", retentionResult.RowsPruned["terraform_module_declarations"])
	}
	t.Logf("PruneSupersededGenerations: generations_pruned=%d providers_pruned=%d modules_pruned=%d",
		retentionResult.GenerationsPruned,
		retentionResult.RowsPruned["terraform_provider_declarations"],
		retentionResult.RowsPruned["terraform_module_declarations"])
	var postGenA1Providers, postGenA1Modules int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terraform_provider_declarations WHERE generation_id = 'gen-a1'`).Scan(&postGenA1Providers); err != nil {
		t.Fatalf("count post-prune gen-a1 providers: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terraform_module_declarations WHERE generation_id = 'gen-a1'`).Scan(&postGenA1Modules); err != nil {
		t.Fatalf("count post-prune gen-a1 modules: %v", err)
	}
	if postGenA1Providers != 0 || postGenA1Modules != 0 {
		t.Fatalf("PruneSupersededGenerations left gen-a1 rows: providers=%d modules=%d, want (0, 0)", postGenA1Providers, postGenA1Modules)
	}
	var postGenA2Providers, postGenA2Modules int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terraform_provider_declarations WHERE generation_id = 'gen-a2'`).Scan(&postGenA2Providers); err != nil {
		t.Fatalf("count retained gen-a2 providers: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terraform_module_declarations WHERE generation_id = 'gen-a2'`).Scan(&postGenA2Modules); err != nil {
		t.Fatalf("count retained gen-a2 modules: %v", err)
	}
	if postGenA2Providers != 3 || postGenA2Modules != 2 {
		t.Fatalf("retained gen-a2 counts = (%d, %d), want (3, 2)", postGenA2Providers, postGenA2Modules)
	}
}

type explainPlanNode struct {
	NodeType     string            `json:"Node Type"`
	RelationName string            `json:"Relation Name"`
	IndexName    string            `json:"Index Name"`
	SharedHit    int64             `json:"Shared Hit Blocks"`
	SharedRead   int64             `json:"Shared Read Blocks"`
	Plans        []explainPlanNode `json:"Plans"`
}

type explainRoot struct {
	Plan          explainPlanNode `json:"Plan"`
	ExecutionTime float64         `json:"Execution Time"`
}

func runExplainJSON(ctx context.Context, t *testing.T, db *sql.DB, label, query string, args ...any) (explainRoot, string) {
	t.Helper()
	var raw string
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %s: %v", label, err)
	}
	var roots []explainRoot
	if err := json.Unmarshal([]byte(raw), &roots); err != nil || len(roots) == 0 {
		t.Fatalf("parse EXPLAIN %s: %v", label, err)
	}
	return roots[0], raw
}

func planUsesIndex(node explainPlanNode, indexName string) bool {
	if node.IndexName == indexName {
		return true
	}
	for _, child := range node.Plans {
		if planUsesIndex(child, indexName) {
			return true
		}
	}
	return false
}

func planUsesIndexScan(node explainPlanNode, indexName string) bool {
	if node.NodeType == "Index Scan" && node.IndexName == indexName {
		return true
	}
	for _, child := range node.Plans {
		if planUsesIndexScan(child, indexName) {
			return true
		}
	}
	return false
}

func planHasSeqScanOn(node explainPlanNode, table string) bool {
	if node.NodeType == "Seq Scan" && node.RelationName == table {
		return true
	}
	for _, child := range node.Plans {
		if planHasSeqScanOn(child, table) {
			return true
		}
	}
	return false
}

type capturedSQL struct {
	query string
	args  []any
}

type captureQueryer struct {
	inner     db.Queryer
	lastQuery string
	lastArgs  []any
	bySummary map[string]capturedSQL
}

func (c *captureQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	c.lastQuery = query
	c.lastArgs = append([]any(nil), args...)
	if summary := db.QuerySummaryFromContext(ctx); summary != "" {
		if c.bySummary == nil {
			c.bySummary = make(map[string]capturedSQL)
		}
		c.bySummary[summary] = capturedSQL{
			query: query,
			args:  append([]any(nil), args...),
		}
	}
	return c.inner.QueryContext(ctx, query, args...)
}

func TestTerraformCatalogLiveExplainPlansAndBudgets(t *testing.T) {
	ctx, sqlDB := openTerraformCatalogProofDB(t)
	now := time.Now().UTC()

	// Seed 512 active repositories with 5 providers + 3 modules each (2,560 providers, 1,536 modules).
	writer := terraformcatalog.NewWriter(postgres.SQLDB{DB: sqlDB})
	providersCatalog := []string{
		"registry.terraform.io/hashicorp/aws",
		"registry.terraform.io/hashicorp/google",
		"registry.terraform.io/hashicorp/azurerm",
		"registry.terraform.io/hashicorp/random",
		"registry.terraform.io/hashicorp/kubernetes",
	}
	modulesCatalog := []string{
		"terraform-aws-modules/vpc/aws",
		"terraform-aws-modules/eks/aws",
		"github.com/acme/tf-net",
	}

	for i := 0; i < 512; i++ {
		repoID := fmt.Sprintf("repo-%04d", i)
		scopeID := "git:" + repoID
		genID := "gen-" + repoID
		seedScopeGen(ctx, t, sqlDB, scopeID, "repository", "git", genID, map[string]string{genID: "active"}, now)

		provs := make([]terraformcatalog.ProviderDeclarationRow, 0, len(providersCatalog))
		for pIdx, src := range providersCatalog {
			maj := 4 + (i % 3)
			minV := i % 20
			provs = append(provs, terraformcatalog.ProviderDeclarationRow{
				RepoID: repoID, RelativePath: ".terraform.lock.hcl", LineNumber: pIdx + 1,
				ProviderName: fmt.Sprintf("p%d", pIdx), ProviderSource: src,
				SourceKind:   terraformcatalog.ProviderSourceKindLockfile,
				RawVersion:   fmt.Sprintf("%d.%d.0", maj, minV),
				SpecKind:     terraformcatalog.SpecKindExact,
				VersionMajor: liveIntPtr(maj), VersionMinor: liveIntPtr(minV), VersionPatch: liveIntPtr(0),
			})
		}
		mods := make([]terraformcatalog.ModuleDeclarationRow, 0, len(modulesCatalog))
		for mIdx, src := range modulesCatalog {
			maj := 3 + (i % 4)
			rawSrc := src
			kind := terraformcatalog.ModuleSourceKindRegistry
			if src == "github.com/acme/tf-net" {
				rawSrc = fmt.Sprintf("git::https://github.com/acme/tf-net.git?ref=v%d.1.0", maj)
				kind = terraformcatalog.ModuleSourceKindGit
			}
			mods = append(mods, terraformcatalog.ModuleDeclarationRow{
				RepoID: repoID, RelativePath: "main.tf", LineNumber: (mIdx + 1) * 10,
				ModuleName: fmt.Sprintf("m%d", mIdx), Source: rawSrc, NormalizedSource: src,
				SourceKind: kind,
				RawVersion: fmt.Sprintf("%d.1.0", maj), SpecKind: terraformcatalog.SpecKindExact,
				VersionMajor: liveIntPtr(maj), VersionMinor: liveIntPtr(1), VersionPatch: liveIntPtr(0),
			})
		}
		if err := writer.ReplaceScopeGeneration(ctx, scopeID, genID, provs, mods); err != nil {
			t.Fatalf("seed repo %s: %v", repoID, err)
		}
	}

	mustExecLive(ctx, t, sqlDB, "analyze catalog tables",
		`ANALYZE ingestion_scopes, scope_generations, terraform_provider_declarations, terraform_module_declarations`)

	capQ := &captureQueryer{inner: postgres.NewSQLReadStore(sqlDB)}
	reader := terraformcatalog.NewReader(capQ)

	// Plan 1: production ListProviders(provider_source + major_below) anchored on terraform_provider_declarations_source_ver_idx.
	if _, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{
		ProviderSource: "registry.terraform.io/hashicorp/aws",
		VersionBounds:  []int{5},
		Limit:          50,
	}); err != nil {
		t.Fatalf("ListProviders(source_ver): %v", err)
	}
	p1, p1Raw := runExplainJSON(ctx, t, sqlDB, "providers_source_ver", capQ.lastQuery, capQ.lastArgs...)
	t.Logf("EXPLAIN providers_source_ver: exec_ms=%.3f hit=%d read=%d idx=%v seq=%v\n%s",
		p1.ExecutionTime, p1.Plan.SharedHit, p1.Plan.SharedRead,
		planUsesIndex(p1.Plan, "terraform_provider_declarations_source_ver_idx"),
		planHasSeqScanOn(p1.Plan, "terraform_provider_declarations"), p1Raw)
	if !planUsesIndex(p1.Plan, "terraform_provider_declarations_source_ver_idx") {
		t.Fatalf("providers_source_ver did not use terraform_provider_declarations_source_ver_idx: %+v", p1.Plan)
	}
	if planHasSeqScanOn(p1.Plan, "terraform_provider_declarations") {
		t.Fatalf("providers_source_ver used Seq Scan on terraform_provider_declarations: %+v", p1.Plan)
	}
	if p1.ExecutionTime > 50.0 {
		t.Fatalf("providers_source_ver execution time %.3fms exceeds 50ms budget", p1.ExecutionTime)
	}

	// Plan 2: production ListProviders(repo_id + source_kind) anchored on terraform_provider_declarations_repo_kind_idx.
	if _, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{
		RepoID:     "repo-0042",
		SourceKind: terraformcatalog.ProviderSourceKindLockfile,
		Limit:      50,
	}); err != nil {
		t.Fatalf("ListProviders(repo_kind): %v", err)
	}
	p2, p2Raw := runExplainJSON(ctx, t, sqlDB, "providers_repo_kind", capQ.lastQuery, capQ.lastArgs...)
	t.Logf("EXPLAIN providers_repo_kind: exec_ms=%.3f hit=%d read=%d idx=%v seq=%v\n%s",
		p2.ExecutionTime, p2.Plan.SharedHit, p2.Plan.SharedRead,
		planUsesIndex(p2.Plan, "terraform_provider_declarations_repo_kind_idx"),
		planHasSeqScanOn(p2.Plan, "terraform_provider_declarations"), p2Raw)
	if !planUsesIndex(p2.Plan, "terraform_provider_declarations_repo_kind_idx") {
		t.Fatalf("providers_repo_kind did not use terraform_provider_declarations_repo_kind_idx: %+v", p2.Plan)
	}
	if p2.ExecutionTime > 50.0 {
		t.Fatalf("providers_repo_kind execution time %.3fms exceeds 50ms budget", p2.ExecutionTime)
	}

	// Plan 3: production HTTP handler ListModules with raw git URL normalized
	// through request parsing -> anchored on terraform_module_declarations_source_ver_idx (0 Seq Scans).
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{Capability: tfcatalogquery.ProvidersCapability, Support: tfcatalogquery.ProvidersSupport()},
		querycontract.CapabilityRegistration{Capability: tfcatalogquery.ModulesCapability, Support: tfcatalogquery.ModulesSupport()},
	)
	mux := http.NewServeMux()
	(&tfcatalogquery.Handler{Store: reader, Profile: querycontract.ProfileProduction}).Mount(mux)
	rawGitURL := "git::https://github.com/acme/tf-net.git?ref=v1.4.0"
	modHTTPReq := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/terraform/modules?source="+url.QueryEscape(rawGitURL)+"&version_below=4&limit=50",
		nil,
	)
	modHTTPReq.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	modHTTPRec := httptest.NewRecorder()
	mux.ServeHTTP(modHTTPRec, modHTTPReq)
	if modHTTPRec.Code != http.StatusOK {
		t.Fatalf("HTTP ListModules(raw git url) status=%d body=%s", modHTTPRec.Code, modHTTPRec.Body.String())
	}
	modCap, ok := capQ.bySummary["terraform_catalog.list_modules"]
	if !ok {
		t.Fatal("missing captured terraform_catalog.list_modules SQL from production HTTP handler")
	}
	p3, p3Raw := runExplainJSON(ctx, t, sqlDB, "modules_source_ver_raw_git_url", modCap.query, modCap.args...)
	t.Logf("EXPLAIN modules_source_ver_raw_git_url: exec_ms=%.3f hit=%d read=%d idx=%v seq=%v\n%s",
		p3.ExecutionTime, p3.Plan.SharedHit, p3.Plan.SharedRead,
		planUsesIndex(p3.Plan, "terraform_module_declarations_source_ver_idx"),
		planHasSeqScanOn(p3.Plan, "terraform_module_declarations"), p3Raw)
	if !planUsesIndex(p3.Plan, "terraform_module_declarations_source_ver_idx") {
		t.Fatalf("modules_source_ver_raw_git_url did not use terraform_module_declarations_source_ver_idx: %+v", p3.Plan)
	}
	if planHasSeqScanOn(p3.Plan, "terraform_module_declarations") {
		t.Fatalf("modules_source_ver_raw_git_url used Seq Scan on terraform_module_declarations: %+v", p3.Plan)
	}
	if p3.ExecutionTime > 50.0 {
		t.Fatalf("modules_source_ver_raw_git_url execution time %.3fms exceeds 50ms budget", p3.ExecutionTime)
	}

	// Plan 4: excluded count query for the same raw git URL request.
	exclCap, ok := capQ.bySummary["terraform_catalog.count_excluded_modules"]
	if !ok {
		t.Fatal("missing captured terraform_catalog.count_excluded_modules SQL from production HTTP handler")
	}
	p4, p4Raw := runExplainJSON(ctx, t, sqlDB, "modules_excluded_raw_git_url", exclCap.query, exclCap.args...)
	t.Logf("EXPLAIN modules_excluded_raw_git_url: exec_ms=%.3f hit=%d read=%d idx=%v seq=%v\n%s",
		p4.ExecutionTime, p4.Plan.SharedHit, p4.Plan.SharedRead,
		planUsesIndex(p4.Plan, "terraform_module_declarations_source_ver_idx"),
		planHasSeqScanOn(p4.Plan, "terraform_module_declarations"), p4Raw)
	if p4.ExecutionTime > 50.0 {
		t.Fatalf("modules_excluded_raw_git_url execution time %.3fms exceeds 50ms budget", p4.ExecutionTime)
	}

	// Plan 5: selective grouped query (modules group_by=source_version for github.com/acme/tf-net).
	if _, err := reader.ListModules(ctx, terraformcatalog.ModuleFilter{
		Source:  "github.com/acme/tf-net",
		GroupBy: terraformcatalog.GroupBySourceVersion,
		Limit:   25,
	}); err != nil {
		t.Fatalf("ListModules(group_by=source_version selective): %v", err)
	}
	p5, p5Raw := runExplainJSON(ctx, t, sqlDB, "modules_grouped_source_version_selective", capQ.lastQuery, capQ.lastArgs...)
	t.Logf("EXPLAIN modules_grouped_source_version_selective: exec_ms=%.3f hit=%d read=%d idx=%v seq=%v\n%s",
		p5.ExecutionTime, p5.Plan.SharedHit, p5.Plan.SharedRead,
		planUsesIndex(p5.Plan, "terraform_module_declarations_source_ver_idx"),
		planHasSeqScanOn(p5.Plan, "terraform_module_declarations"), p5Raw)
	if p5.ExecutionTime > 50.0 {
		t.Fatalf("modules_grouped_source_version_selective execution time %.3fms exceeds 50ms budget", p5.ExecutionTime)
	}

	// Plans 6 & 7: production PruneSupersededGenerations explicit per-generation
	// deletes anchored on terraform_*_declarations_generation_idx inside a
	// rolled-back transaction.
	retentionTx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx for retention explain: %v", err)
	}
	defer func() { _ = retentionTx.Rollback() }()
	var preProvCount, preModCount int
	if err := retentionTx.QueryRowContext(ctx,
		`SELECT count(*) FROM terraform_provider_declarations WHERE generation_id = $1`,
		"gen-repo-0042").Scan(&preProvCount); err != nil {
		t.Fatalf("count pre-delete providers: %v", err)
	}
	if err := retentionTx.QueryRowContext(ctx,
		`SELECT count(*) FROM terraform_module_declarations WHERE generation_id = $1`,
		"gen-repo-0042").Scan(&preModCount); err != nil {
		t.Fatalf("count pre-delete modules: %v", err)
	}
	if preProvCount == 0 || preModCount == 0 {
		t.Fatalf("expected populated rows before retention delete explain, got providers=%d modules=%d", preProvCount, preModCount)
	}
	pruneGenIDs := array.StringArray{"gen-repo-0042"}
	var retentionProvRaw, retentionModRaw string
	if err := retentionTx.QueryRowContext(ctx,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+statements.DeleteTerraformProviderDeclarationsForGenerations,
		pruneGenIDs).Scan(&retentionProvRaw); err != nil {
		t.Fatalf("EXPLAIN retention delete providers: %v", err)
	}
	var retentionProvRoots []explainRoot
	if err := json.Unmarshal([]byte(retentionProvRaw), &retentionProvRoots); err != nil || len(retentionProvRoots) == 0 {
		t.Fatalf("parse EXPLAIN retention delete providers: %v", err)
	}
	t.Logf("EXPLAIN retention_delete_providers: exec_ms=%.3f hit=%d read=%d idx=%v idx_scan=%v seq=%v\n%s",
		retentionProvRoots[0].ExecutionTime, retentionProvRoots[0].Plan.SharedHit, retentionProvRoots[0].Plan.SharedRead,
		planUsesIndex(retentionProvRoots[0].Plan, "terraform_provider_declarations_generation_idx"),
		planUsesIndexScan(retentionProvRoots[0].Plan, "terraform_provider_declarations_generation_idx"),
		planHasSeqScanOn(retentionProvRoots[0].Plan, "terraform_provider_declarations"), retentionProvRaw)
	if !planUsesIndexScan(retentionProvRoots[0].Plan, "terraform_provider_declarations_generation_idx") {
		t.Fatalf("retention provider delete did not use Index Scan on terraform_provider_declarations_generation_idx: %+v", retentionProvRoots[0].Plan)
	}
	if planHasSeqScanOn(retentionProvRoots[0].Plan, "terraform_provider_declarations") {
		t.Fatalf("retention provider delete used Seq Scan on terraform_provider_declarations: %+v", retentionProvRoots[0].Plan)
	}
	if err := retentionTx.QueryRowContext(ctx,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+statements.DeleteTerraformModuleDeclarationsForGenerations,
		pruneGenIDs).Scan(&retentionModRaw); err != nil {
		t.Fatalf("EXPLAIN retention delete modules: %v", err)
	}
	var retentionModRoots []explainRoot
	if err := json.Unmarshal([]byte(retentionModRaw), &retentionModRoots); err != nil || len(retentionModRoots) == 0 {
		t.Fatalf("parse EXPLAIN retention delete modules: %v", err)
	}
	t.Logf("EXPLAIN retention_delete_modules: exec_ms=%.3f hit=%d read=%d idx=%v idx_scan=%v seq=%v\n%s",
		retentionModRoots[0].ExecutionTime, retentionModRoots[0].Plan.SharedHit, retentionModRoots[0].Plan.SharedRead,
		planUsesIndex(retentionModRoots[0].Plan, "terraform_module_declarations_generation_idx"),
		planUsesIndexScan(retentionModRoots[0].Plan, "terraform_module_declarations_generation_idx"),
		planHasSeqScanOn(retentionModRoots[0].Plan, "terraform_module_declarations"), retentionModRaw)
	if !planUsesIndexScan(retentionModRoots[0].Plan, "terraform_module_declarations_generation_idx") {
		t.Fatalf("retention module delete did not use Index Scan on terraform_module_declarations_generation_idx: %+v", retentionModRoots[0].Plan)
	}
	if planHasSeqScanOn(retentionModRoots[0].Plan, "terraform_module_declarations") {
		t.Fatalf("retention module delete used Seq Scan on terraform_module_declarations: %+v", retentionModRoots[0].Plan)
	}
	var postProvCount, postModCount int
	if err := retentionTx.QueryRowContext(ctx,
		`SELECT count(*) FROM terraform_provider_declarations WHERE generation_id = $1`,
		"gen-repo-0042").Scan(&postProvCount); err != nil {
		t.Fatalf("count post-delete providers: %v", err)
	}
	if err := retentionTx.QueryRowContext(ctx,
		`SELECT count(*) FROM terraform_module_declarations WHERE generation_id = $1`,
		"gen-repo-0042").Scan(&postModCount); err != nil {
		t.Fatalf("count post-delete modules: %v", err)
	}
	if postProvCount != 0 || postModCount != 0 {
		t.Fatalf("expected explicit retention deletes to clear rows for gen-repo-0042 (pre=%d/%d), got post=%d/%d",
			preProvCount, preModCount, postProvCount, postModCount)
	}
	_ = retentionTx.Rollback()

	// Also prove keyset pagination walks ALL matching pages cleanly without duplicates or early exit.
	expectedMatching := 0
	for i := 0; i < 512; i++ {
		if 4+(i%3) < 5 {
			expectedMatching++
		}
	}
	seen := make(map[string]struct{}, expectedMatching)
	var cursor *terraformcatalog.ProviderCursor
	completed := false
	for pages := 0; pages < 20; pages++ {
		page, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{
			ProviderSource: "registry.terraform.io/hashicorp/aws",
			VersionBounds:  []int{5},
			Limit:          40,
			Cursor:         cursor,
		})
		if err != nil {
			t.Fatalf("ListProviders page %d: %v", pages, err)
		}
		for _, row := range page.Rows {
			key := row.ScopeID + ":" + row.RelativePath + ":" + row.ProviderName
			if _, dup := seen[key]; dup {
				t.Fatalf("duplicate key across keyset pages: %s", key)
			}
			seen[key] = struct{}{}
		}
		if !page.Truncated {
			completed = true
			break
		}
		if page.NextCursor == nil || page.NextCursor.GroupBy != terraformcatalog.GroupByNone {
			t.Fatalf("page %d NextCursor = %+v, want GroupBy=%q", pages, page.NextCursor, terraformcatalog.GroupByNone)
		}
		cursor = page.NextCursor
	}
	if !completed {
		t.Fatalf("keyset walk did not terminate within 20 pages; seen=%d", len(seen))
	}
	if len(seen) != expectedMatching {
		t.Fatalf("keyset walk row count = %d, want exact %d", len(seen), expectedMatching)
	}

	// Verify multi-page grouped cursor walks (providers group_by=repo and modules group_by=repo).
	seenProvGroups := make(map[string]struct{}, 512*len(providersCatalog))
	var provGrpCur *terraformcatalog.ProviderCursor
	provGrpDone := false
	for pages := 0; pages < 40; pages++ {
		gPage, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{
			GroupBy: terraformcatalog.GroupByRepo,
			Limit:   100,
			Cursor:  provGrpCur,
		})
		if err != nil {
			t.Fatalf("ListProviders(group_by=repo, page=%d): %v", pages, err)
		}
		for _, g := range gPage.Groups {
			key := g.RepoID + ":" + g.ProviderSource
			if _, dup := seenProvGroups[key]; dup {
				t.Fatalf("duplicate grouped provider key across cursor pages: %s", key)
			}
			seenProvGroups[key] = struct{}{}
		}
		if !gPage.Truncated {
			provGrpDone = true
			break
		}
		if gPage.NextCursor == nil || gPage.NextCursor.GroupBy != terraformcatalog.GroupByRepo {
			t.Fatalf("grouped provider cursor = %+v, want GroupBy=%q", gPage.NextCursor, terraformcatalog.GroupByRepo)
		}
		provGrpCur = gPage.NextCursor
	}
	if !provGrpDone || len(seenProvGroups) != 512*len(providersCatalog) {
		t.Fatalf("grouped provider walk done=%v count=%d, want true and %d", provGrpDone, len(seenProvGroups), 512*len(providersCatalog))
	}

	seenModGroups := make(map[string]struct{}, 512*len(modulesCatalog))
	var modGrpCur *terraformcatalog.ModuleCursor
	modGrpDone := false
	for pages := 0; pages < 40; pages++ {
		gPage, err := reader.ListModules(ctx, terraformcatalog.ModuleFilter{
			GroupBy: terraformcatalog.GroupByRepo,
			Limit:   100,
			Cursor:  modGrpCur,
		})
		if err != nil {
			t.Fatalf("ListModules(group_by=repo, page=%d): %v", pages, err)
		}
		for _, g := range gPage.Groups {
			key := g.RepoID + ":" + g.NormalizedSource + ":" + g.SourceKind
			if _, dup := seenModGroups[key]; dup {
				t.Fatalf("duplicate grouped module key across cursor pages: %s", key)
			}
			seenModGroups[key] = struct{}{}
		}
		if !gPage.Truncated {
			modGrpDone = true
			break
		}
		if gPage.NextCursor == nil || gPage.NextCursor.GroupBy != terraformcatalog.GroupByRepo {
			t.Fatalf("grouped module cursor = %+v, want GroupBy=%q", gPage.NextCursor, terraformcatalog.GroupByRepo)
		}
		modGrpCur = gPage.NextCursor
	}
	if !modGrpDone || len(seenModGroups) != 512*len(modulesCatalog) {
		t.Fatalf("grouped module walk done=%v count=%d, want true and %d", modGrpDone, len(seenModGroups), 512*len(modulesCatalog))
	}

	// Verify all remaining group_by rollups execute cleanly on live PG 18.7.
	for _, groupBy := range []string{terraformcatalog.GroupByProviderSource, terraformcatalog.GroupByVersion} {
		gPage, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{GroupBy: groupBy, Limit: 25})
		if err != nil || len(gPage.Groups) == 0 {
			t.Fatalf("ListProviders(group_by=%s) = %d groups, err=%v", groupBy, len(gPage.Groups), err)
		}
	}
	for _, groupBy := range []string{terraformcatalog.GroupBySource, terraformcatalog.GroupBySourceVersion} {
		gPage, err := reader.ListModules(ctx, terraformcatalog.ModuleFilter{GroupBy: groupBy, Limit: 25})
		if err != nil || len(gPage.Groups) == 0 {
			t.Fatalf("ListModules(group_by=%s) = %d groups, err=%v", groupBy, len(gPage.Groups), err)
		}
		if len(gPage.Groups[0].ConsumerRepoIDs) == 0 {
			t.Fatalf("ListModules(group_by=%s) returned empty ConsumerRepoIDs on group %+v", groupBy, gPage.Groups[0])
		}
	}
	_ = array.StringArray{}
}

func TestTerraformCatalogLiveConcurrentReplaceAndRead(t *testing.T) {
	ctx, sqlDB := openTerraformCatalogProofDB(t)
	now := time.Now().UTC()

	for i := 0; i < 8; i++ {
		scopeID := fmt.Sprintf("git:conc-%d", i)
		genID := fmt.Sprintf("gen-conc-%d", i)
		seedScopeGen(ctx, t, sqlDB, scopeID, "repository", "git", genID, map[string]string{genID: "active"}, now)
	}

	writer := terraformcatalog.NewWriter(postgres.SQLDB{DB: sqlDB})
	reader := terraformcatalog.NewReader(postgres.NewSQLReadStore(sqlDB))

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for i := 0; i < 8; i++ {
		i := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			scopeID := fmt.Sprintf("git:conc-%d", i)
			genID := fmt.Sprintf("gen-conc-%d", i)
			repoID := fmt.Sprintf("conc-%d", i)
			for iter := 0; iter < 5; iter++ {
				if err := writer.ReplaceScopeGeneration(ctx, scopeID, genID, []terraformcatalog.ProviderDeclarationRow{{
					RepoID: repoID, RelativePath: ".terraform.lock.hcl", LineNumber: 1,
					ProviderName: "aws", ProviderSource: "registry.terraform.io/hashicorp/aws",
					SourceKind: terraformcatalog.ProviderSourceKindLockfile, RawVersion: "5.42.0",
					SpecKind: terraformcatalog.SpecKindExact, VersionMajor: liveIntPtr(5), VersionMinor: liveIntPtr(42), VersionPatch: liveIntPtr(0),
				}}, nil); err != nil {
					errCh <- err
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for iter := 0; iter < 10; iter++ {
				if _, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{Limit: 20}); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent replace/read error: %v", err)
	}

	page, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{Limit: 50})
	if err != nil {
		t.Fatalf("final ListProviders: %v", err)
	}
	if len(page.Rows) != 8 {
		t.Fatalf("final concurrent row count = %d, want 8", len(page.Rows))
	}
}

func TestTerraformCatalogLiveSameGenerationConcurrentReplay(t *testing.T) {
	ctx, sqlDB := openTerraformCatalogProofDB(t)
	now := time.Now().UTC()

	const (
		scopeID = "git:same-gen-replay"
		genID   = "gen-replay-1"
		repoID  = "same-gen-replay"
	)
	seedScopeGen(ctx, t, sqlDB, scopeID, "repository", "git", genID, map[string]string{genID: "active"}, now)

	providers := make([]terraformcatalog.ProviderDeclarationRow, 0, 5)
	for i := 0; i < 5; i++ {
		providers = append(providers, terraformcatalog.ProviderDeclarationRow{
			RepoID:         repoID,
			RelativePath:   ".terraform.lock.hcl",
			LineNumber:     i + 1,
			ProviderName:   fmt.Sprintf("p%d", i),
			ProviderSource: fmt.Sprintf("registry.terraform.io/hashicorp/p%d", i),
			SourceKind:     terraformcatalog.ProviderSourceKindLockfile,
			RawVersion:     "5.10.0",
			SpecKind:       terraformcatalog.SpecKindExact,
			VersionMajor:   liveIntPtr(5),
			VersionMinor:   liveIntPtr(10),
			VersionPatch:   liveIntPtr(0),
		})
	}
	modules := make([]terraformcatalog.ModuleDeclarationRow, 0, 3)
	for i := 0; i < 3; i++ {
		modules = append(modules, terraformcatalog.ModuleDeclarationRow{
			RepoID:           repoID,
			RelativePath:     "main.tf",
			LineNumber:       (i + 1) * 10,
			ModuleName:       fmt.Sprintf("mod_%d", i),
			Source:           fmt.Sprintf("terraform-aws-modules/mod-%d/aws", i),
			NormalizedSource: fmt.Sprintf("terraform-aws-modules/mod-%d/aws", i),
			SourceKind:       terraformcatalog.ModuleSourceKindRegistry,
			RawVersion:       "4.2.0",
			SpecKind:         terraformcatalog.SpecKindExact,
			VersionMajor:     liveIntPtr(4),
			VersionMinor:     liveIntPtr(2),
			VersionPatch:     liveIntPtr(0),
		})
	}

	writer := terraformcatalog.NewWriter(postgres.SQLDB{DB: sqlDB})
	reader := terraformcatalog.NewReader(postgres.NewSQLReadStore(sqlDB))

	const writerWorkers = 8
	const readerWorkers = 4
	var wg sync.WaitGroup
	errCh := make(chan error, writerWorkers+readerWorkers)

	for w := 0; w < writerWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 10; iter++ {
				if err := writer.ReplaceScopeGeneration(ctx, scopeID, genID, providers, modules); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	for r := 0; r < readerWorkers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 20; iter++ {
				if _, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{RepoID: repoID, Limit: 20}); err != nil {
					errCh <- err
					return
				}
				if _, err := reader.ListModules(ctx, terraformcatalog.ModuleFilter{RepoID: repoID, Limit: 20}); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("same-generation concurrent replay error: %v", err)
	}

	provPage, err := reader.ListProviders(ctx, terraformcatalog.ProviderFilter{RepoID: repoID, Limit: 50})
	if err != nil {
		t.Fatalf("final ListProviders: %v", err)
	}
	if len(provPage.Rows) != len(providers) {
		t.Fatalf("final provider count = %d, want exact %d", len(provPage.Rows), len(providers))
	}
	modPage, err := reader.ListModules(ctx, terraformcatalog.ModuleFilter{RepoID: repoID, Limit: 50})
	if err != nil {
		t.Fatalf("final ListModules: %v", err)
	}
	if len(modPage.Rows) != len(modules) {
		t.Fatalf("final module count = %d, want exact %d", len(modPage.Rows), len(modules))
	}
}
