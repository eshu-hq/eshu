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

	t.Run("interpolation_sanitization_and_module_reads", func(t *testing.T) {
		subCtx, subDB := openTerraformCatalogProofDB(t)
		subNow := time.Now().UTC()

		seedScopeGen(subCtx, t, subDB, "git:repo-alpha", "repository", "git", "gen-alpha-1", map[string]string{"gen-alpha-1": "active"}, subNow)
		seedScopeGen(subCtx, t, subDB, "git:repo-beta", "repository", "git", "gen-beta-1", map[string]string{"gen-beta-1": "active"}, subNow)
		seedScopeGen(subCtx, t, subDB, "git:repo-writer", "repository", "git", "gen-writer-1", map[string]string{"gen-writer-1": "active"}, subNow)

		insertRawModule := func(
			label, scopeID, genID, repoID, relPath string,
			line int,
			modName, source, normSource, sourceKind, rawVer, specKind string,
			maj, minV, pat any,
		) {
			t.Helper()
			mustExecLive(subCtx, t, subDB, label, `
INSERT INTO terraform_module_declarations (
	scope_id, generation_id, repo_id, relative_path, line_number,
	module_name, source, normalized_source, source_kind, raw_version,
	spec_kind, version_major, version_minor, version_patch, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
				scopeID, genID, repoID, relPath, line,
				modName, source, normSource, sourceKind, rawVer,
				specKind, maj, minV, pat, subNow)
		}

		// Seed pre-reprojection rows directly via SQL to verify live PG18 read
		// sanitization and normalized_source-only exclusion across all read modes.
		insertRawModule("seed clean exact", "git:repo-alpha", "gen-alpha-1", "repo-alpha", "main.tf", 10,
			"clean_vpc",
			"git::https://github.com/acme/tf-modules.git//vpc?ref=v1.2.3",
			"github.com/acme/tf-modules//vpc",
			terraformcatalog.ModuleSourceKindGit, "v1.2.3", terraformcatalog.SpecKindExact, 1, 2, 3)
		insertRawModule("seed pre-reprojection ref interp", "git:repo-alpha", "gen-alpha-1", "repo-alpha", "main.tf", 20,
			"interp_ref_wrapper",
			"git::git@github.com:acme/tf-modules.git//wrapper?ref=${feature.version.value}",
			"github.com/acme/tf-modules//wrapper",
			terraformcatalog.ModuleSourceKindGit, "${feature.version.value}", terraformcatalog.SpecKindUnresolved, nil, nil, nil)
		insertRawModule("seed pre-reprojection userinfo interp", "git:repo-alpha", "gen-alpha-1", "repo-alpha", "main.tf", 30,
			"interp_userinfo_gitlab",
			"git::https://oauth2:${var.token}@gitlab.com/org/repo.git?ref=v1",
			"gitlab.com/org/repo",
			terraformcatalog.ModuleSourceKindGit, "v1", terraformcatalog.SpecKindPartial, 1, nil, nil)
		insertRawModule("seed dirty normalized hcl", "git:repo-alpha", "gen-alpha-1", "repo-alpha", "main.tf", 40,
			"dirty_hcl_norm",
			"git::${feature.mod.value}//vpc",
			"${feature.mod.value}//vpc",
			terraformcatalog.ModuleSourceKindGit, "", terraformcatalog.SpecKindUnresolved, nil, nil, nil)
		insertRawModule("seed dirty normalized template", "git:repo-alpha", "gen-alpha-1", "repo-alpha", "main.tf", 50,
			"dirty_tmpl_norm",
			"{{ .ModuleSource }}",
			"{{ .ModuleSource }}",
			terraformcatalog.ModuleSourceKindLocal, "", terraformcatalog.SpecKindUnresolved, nil, nil, nil)
		insertRawModule("seed beta pre-reprojection ref interp", "git:repo-beta", "gen-beta-1", "repo-beta", "main.tf", 10,
			"beta_wrapper_interp",
			"git::git@github.com:acme/tf-modules.git//wrapper?ref=${local.ver}",
			"github.com/acme/tf-modules//wrapper",
			terraformcatalog.ModuleSourceKindGit, "${local.ver}", terraformcatalog.SpecKindUnresolved, nil, nil, nil)
		insertRawModule("seed beta exact wrapper", "git:repo-beta", "gen-beta-1", "repo-beta", "main.tf", 20,
			"beta_wrapper_exact",
			"git::https://github.com/acme/tf-modules.git//wrapper?ref=v2.0.0",
			"github.com/acme/tf-modules//wrapper",
			terraformcatalog.ModuleSourceKindGit, "v2.0.0", terraformcatalog.SpecKindExact, 2, 0, 0)

		subReader := terraformcatalog.NewReader(postgres.NewSQLReadStore(subDB))
		subWriter := terraformcatalog.NewWriter(postgres.SQLDB{DB: subDB})

		assertSanitizedRow := func(t *testing.T, row terraformcatalog.ModuleDeclarationRow) {
			t.Helper()
			for _, field := range []string{row.Source, row.NormalizedSource, row.RawVersion} {
				if strings.Contains(field, "${") || strings.Contains(field, "{{") {
					t.Fatalf("row %q leaked raw interpolation token: %+v", row.ModuleName, row)
				}
			}
			if strings.Contains(row.Source, "oauth2:") {
				t.Fatalf("row %q leaked URL userinfo in source: %+v", row.ModuleName, row)
			}
		}

		// 1. Plain ungrouped ListModules (no Source/RepoID filter).
		plainPage, err := subReader.ListModules(subCtx, terraformcatalog.ModuleFilter{
			GroupBy: terraformcatalog.GroupByNone,
			Limit:   50,
		})
		if err != nil {
			t.Fatalf("ListModules(plain): %v", err)
		}
		if len(plainPage.Rows) != 5 {
			t.Fatalf("ListModules(plain) row count = %d, want 5; rows=%+v", len(plainPage.Rows), plainPage.Rows)
		}
		plainByName := make(map[string]terraformcatalog.ModuleDeclarationRow, len(plainPage.Rows))
		for _, row := range plainPage.Rows {
			assertSanitizedRow(t, row)
			plainByName[row.ModuleName] = row
		}
		if got := plainByName["interp_ref_wrapper"]; got.Source != "git::git@github.com:acme/tf-modules.git//wrapper" || got.RawVersion != "" {
			t.Fatalf("plain interp_ref_wrapper = %+v, want sanitized source and empty raw_version", got)
		}
		if got := plainByName["interp_userinfo_gitlab"]; got.Source != "gitlab.com/org/repo" || got.RawVersion != "v1" {
			t.Fatalf("plain interp_userinfo_gitlab = %+v, want normalized_source fallback and raw_version v1", got)
		}

		// 2. Selective CTE ungrouped ListModules (RepoID and Source filters).
		cteRepoPage, err := subReader.ListModules(subCtx, terraformcatalog.ModuleFilter{
			GroupBy: terraformcatalog.GroupByNone,
			RepoID:  "repo-alpha",
			Limit:   50,
		})
		if err != nil {
			t.Fatalf("ListModules(selective CTE repo): %v", err)
		}
		if len(cteRepoPage.Rows) != 3 {
			t.Fatalf("ListModules(selective CTE repo) row count = %d, want 3; rows=%+v", len(cteRepoPage.Rows), cteRepoPage.Rows)
		}
		cteByName := make(map[string]terraformcatalog.ModuleDeclarationRow, len(cteRepoPage.Rows))
		for _, row := range cteRepoPage.Rows {
			assertSanitizedRow(t, row)
			cteByName[row.ModuleName] = row
		}
		if got := cteByName["interp_ref_wrapper"]; got.Source != "git::git@github.com:acme/tf-modules.git//wrapper" || got.RawVersion != "" {
			t.Fatalf("CTE interp_ref_wrapper = %+v, want sanitized source and empty raw_version", got)
		}
		if got := cteByName["interp_userinfo_gitlab"]; got.Source != "gitlab.com/org/repo" || got.RawVersion != "v1" {
			t.Fatalf("CTE interp_userinfo_gitlab = %+v, want normalized_source fallback and raw_version v1", got)
		}

		cteSourcePage, err := subReader.ListModules(subCtx, terraformcatalog.ModuleFilter{
			GroupBy: terraformcatalog.GroupByNone,
			Source:  "gitlab.com/org/repo",
			Limit:   50,
		})
		if err != nil {
			t.Fatalf("ListModules(selective CTE source): %v", err)
		}
		if len(cteSourcePage.Rows) != 1 || cteSourcePage.Rows[0].Source != "gitlab.com/org/repo" || cteSourcePage.Rows[0].RawVersion != "v1" {
			t.Fatalf("ListModules(selective CTE source) = %+v, want single sanitized gitlab.com/org/repo row", cteSourcePage.Rows)
		}

		// 3. Grouped by source.
		sourceGroupsPage, err := subReader.ListModules(subCtx, terraformcatalog.ModuleFilter{
			GroupBy: terraformcatalog.GroupBySource,
			Limit:   50,
		})
		if err != nil {
			t.Fatalf("ListModules(group_by=source): %v", err)
		}
		if len(sourceGroupsPage.Groups) != 3 {
			t.Fatalf("ListModules(group_by=source) groups = %d, want 3; got %+v", len(sourceGroupsPage.Groups), sourceGroupsPage.Groups)
		}
		if g := sourceGroupsPage.Groups[1]; g.NormalizedSource != "github.com/acme/tf-modules//wrapper" || g.DeclarationCount != 3 || g.ConsumerCount != 2 {
			t.Fatalf("source group[1] = %+v, want wrapper decl=3 consumers=2", g)
		}

		// 4. Grouped by source_version with keyset cursor pagination (Limit: 1).
		var svGroups []terraformcatalog.ModuleGroupRow
		var cursor *terraformcatalog.ModuleCursor
		for pageNum := 0; pageNum < 10; pageNum++ {
			svPage, err := subReader.ListModules(subCtx, terraformcatalog.ModuleFilter{
				GroupBy: terraformcatalog.GroupBySourceVersion,
				Limit:   1,
				Cursor:  cursor,
			})
			if err != nil {
				t.Fatalf("ListModules(group_by=source_version page %d): %v", pageNum, err)
			}
			svGroups = append(svGroups, svPage.Groups...)
			if !svPage.Truncated {
				if svPage.NextCursor != nil {
					t.Fatalf("final source_version page unexpectedly returned NextCursor=%+v", svPage.NextCursor)
				}
				break
			}
			if svPage.NextCursor == nil {
				t.Fatalf("truncated source_version page %d missing NextCursor", pageNum)
			}
			cursor = svPage.NextCursor
		}
		if len(svGroups) != 4 {
			t.Fatalf("source_version paginated group count = %d, want 4; got %+v", len(svGroups), svGroups)
		}
		for _, g := range svGroups {
			if strings.Contains(g.RawVersion, "${") || strings.Contains(g.RawVersion, "{{") ||
				strings.Contains(g.NormalizedSource, "${") || strings.Contains(g.NormalizedSource, "{{") {
				t.Fatalf("source_version group leaked interpolation: %+v", g)
			}
		}
		if g := svGroups[1]; g.NormalizedSource != "github.com/acme/tf-modules//wrapper" || g.RawVersion != "" || g.SpecKind != terraformcatalog.SpecKindUnresolved || g.DeclarationCount != 2 || g.ConsumerCount != 2 {
			t.Fatalf("source_version group[1] = %+v, want merged sanitized unresolved wrapper decl=2 consumers=2", g)
		}
		if g := svGroups[2]; g.NormalizedSource != "github.com/acme/tf-modules//wrapper" || g.RawVersion != "v2.0.0" || g.SpecKind != terraformcatalog.SpecKindExact || g.DeclarationCount != 1 {
			t.Fatalf("source_version group[2] = %+v, want exact wrapper v2.0.0 decl=1", g)
		}

		// 5. Grouped by repo.
		repoGroupsPage, err := subReader.ListModules(subCtx, terraformcatalog.ModuleFilter{
			GroupBy: terraformcatalog.GroupByRepo,
			Limit:   50,
		})
		if err != nil {
			t.Fatalf("ListModules(group_by=repo): %v", err)
		}
		if len(repoGroupsPage.Groups) != 4 {
			t.Fatalf("ListModules(group_by=repo) groups = %d, want 4; got %+v", len(repoGroupsPage.Groups), repoGroupsPage.Groups)
		}

		// 6. CountExcludedModules excludes dirty normalized_source rows while counting clean unresolved rows.
		excluded, err := subReader.CountExcludedModules(subCtx, terraformcatalog.ModuleFilter{
			VersionBounds: []int{5},
		})
		if err != nil {
			t.Fatalf("CountExcludedModules: %v", err)
		}
		if excluded.Total != 2 || excluded.BySpecKind[terraformcatalog.SpecKindUnresolved] != 2 {
			t.Fatalf("CountExcludedModules = %+v, want total=2 unresolved=2", excluded)
		}

		// 7. ListModuleConsumerCounts counts clean normalized_source rows and ignores dirty ones.
		counts, err := subReader.ListModuleConsumerCounts(subCtx, []string{
			"github.com/acme/tf-modules//vpc",
			"github.com/acme/tf-modules//wrapper",
			"gitlab.com/org/repo",
			"${feature.mod.value}//vpc",
			"{{ .ModuleSource }}",
		}, terraformcatalog.ModuleFilter{})
		if err != nil {
			t.Fatalf("ListModuleConsumerCounts: %v", err)
		}
		if counts["github.com/acme/tf-modules//vpc"] != 1 ||
			counts["github.com/acme/tf-modules//wrapper"] != 2 ||
			counts["gitlab.com/org/repo"] != 1 ||
			counts["${feature.mod.value}//vpc"] != 0 ||
			counts["{{ .ModuleSource }}"] != 0 {
			t.Fatalf("ListModuleConsumerCounts = %+v, want vpc=1 wrapper=2 gitlab=1 dirty=0", counts)
		}

		// 8. Writer.ReplaceScopeGeneration placeholder filtering + atomic delete on replay.
		if err := subWriter.ReplaceScopeGeneration(subCtx, "git:repo-writer", "gen-writer-1", nil, []terraformcatalog.ModuleDeclarationRow{
			{
				RepoID:           "repo-writer",
				RelativePath:     "main.tf",
				LineNumber:       10,
				ModuleName:       "clean_mod",
				Source:           "terraform-aws-modules/vpc/aws",
				NormalizedSource: "terraform-aws-modules/vpc/aws",
				SourceKind:       terraformcatalog.ModuleSourceKindRegistry,
				RawVersion:       "5.5.0",
				SpecKind:         terraformcatalog.SpecKindExact,
				VersionMajor:     liveIntPtr(5),
				VersionMinor:     liveIntPtr(5),
				VersionPatch:     liveIntPtr(0),
			},
			{
				RepoID:           "repo-writer",
				RelativePath:     "main.tf",
				LineNumber:       20,
				ModuleName:       "dirty_source_hcl",
				Source:           "git::https://github.com/acme/tf-modules.git//vpc?ref=${var.ref}",
				NormalizedSource: "github.com/acme/tf-modules//vpc",
				SourceKind:       terraformcatalog.ModuleSourceKindGit,
				RawVersion:       "",
				SpecKind:         terraformcatalog.SpecKindUnresolved,
			},
			{
				RepoID:           "repo-writer",
				RelativePath:     "main.tf",
				LineNumber:       30,
				ModuleName:       "dirty_norm_tmpl",
				Source:           "{{ .Module }}",
				NormalizedSource: "{{ .Module }}",
				SourceKind:       terraformcatalog.ModuleSourceKindLocal,
				RawVersion:       "",
				SpecKind:         terraformcatalog.SpecKindUnresolved,
			},
			{
				RepoID:           "repo-writer",
				RelativePath:     "main.tf",
				LineNumber:       40,
				ModuleName:       "dirty_ver_dollar",
				Source:           "terraform-aws-modules/eks/aws",
				NormalizedSource: "terraform-aws-modules/eks/aws",
				SourceKind:       terraformcatalog.ModuleSourceKindRegistry,
				RawVersion:       "$EKS_VERSION",
				SpecKind:         terraformcatalog.SpecKindUnresolved,
			},
		}); err != nil {
			t.Fatalf("Writer.ReplaceScopeGeneration(mixed): %v", err)
		}

		countWriterRows := func() int {
			t.Helper()
			var n int
			if err := subDB.QueryRowContext(subCtx,
				`SELECT COUNT(*) FROM terraform_module_declarations WHERE scope_id = $1 AND generation_id = $2`,
				"git:repo-writer", "gen-writer-1",
			).Scan(&n); err != nil {
				t.Fatalf("count writer rows: %v", err)
			}
			return n
		}
		if got := countWriterRows(); got != 1 {
			t.Fatalf("persisted writer row count after mixed batch = %d, want 1", got)
		}
		writerPage, err := subReader.ListModules(subCtx, terraformcatalog.ModuleFilter{RepoID: "repo-writer", Limit: 20})
		if err != nil {
			t.Fatalf("ListModules(repo-writer): %v", err)
		}
		if len(writerPage.Rows) != 1 || writerPage.Rows[0].ModuleName != "clean_mod" {
			t.Fatalf("ListModules(repo-writer) = %+v, want single clean_mod row", writerPage.Rows)
		}

		// Inject a stale pre-reprojection row directly and replay Writer with only
		// placeholder rows to prove atomic delete purges the slice completely.
		insertRawModule("seed stale pre-reprojection row", "git:repo-writer", "gen-writer-1", "repo-writer", "main.tf", 99,
			"stale_dirty_row",
			"git::${feature.mod.value}//stale",
			"${feature.mod.value}//stale",
			terraformcatalog.ModuleSourceKindGit, "", terraformcatalog.SpecKindUnresolved, nil, nil, nil)
		if got := countWriterRows(); got != 2 {
			t.Fatalf("writer row count before atomic replay = %d, want 2", got)
		}

		if err := subWriter.ReplaceScopeGeneration(subCtx, "git:repo-writer", "gen-writer-1", nil, []terraformcatalog.ModuleDeclarationRow{
			{
				RepoID:           "repo-writer",
				RelativePath:     "main.tf",
				LineNumber:       99,
				ModuleName:       "still_dirty",
				Source:           "git::${feature.mod.value}//stale",
				NormalizedSource: "${feature.mod.value}//stale",
				SourceKind:       terraformcatalog.ModuleSourceKindGit,
				RawVersion:       "",
				SpecKind:         terraformcatalog.SpecKindUnresolved,
			},
		}); err != nil {
			t.Fatalf("Writer.ReplaceScopeGeneration(atomic delete replay): %v", err)
		}
		if got := countWriterRows(); got != 0 {
			t.Fatalf("writer row count after atomic delete replay = %d, want 0", got)
		}
	})
}
