// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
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
