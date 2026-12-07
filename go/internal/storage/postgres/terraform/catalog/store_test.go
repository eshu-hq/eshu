// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingTx struct {
	execs      []string
	summaries  []string
	committed  bool
	rolledBack bool
}

func (t *recordingTx) ExecContext(ctx context.Context, query string, _ ...any) (sql.Result, error) {
	t.execs = append(t.execs, query)
	t.summaries = append(t.summaries, db.QuerySummaryFromContext(ctx))
	return nil, nil
}

func (t *recordingTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

func (t *recordingTx) Commit() error {
	t.committed = true
	return nil
}

func (t *recordingTx) Rollback() error {
	t.rolledBack = true
	return nil
}

type recordingBeginner struct {
	tx *recordingTx
}

func (b *recordingBeginner) Begin(context.Context) (db.Transaction, error) {
	return b.tx, nil
}

type panicQueryer struct{}

func (panicQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	panic("QueryContext must not be called for empty scoped grant")
}

func TestWriterReplaceScopeGenerationCommitsDeleteAndInserts(t *testing.T) {
	t.Parallel()

	tx := &recordingTx{}
	writer := NewWriter(&recordingBeginner{tx: tx})
	maj, minV, pat := 5, 42, 0
	err := writer.ReplaceScopeGeneration(
		context.Background(),
		"git:repo-1",
		"gen-1",
		[]ProviderDeclarationRow{{
			RepoID:         "repo-1",
			RelativePath:   ".terraform.lock.hcl",
			LineNumber:     3,
			ProviderName:   "aws",
			ProviderSource: "registry.terraform.io/hashicorp/aws",
			SourceKind:     ProviderSourceKindLockfile,
			RawVersion:     "5.42.0",
			Constraints:    "~> 5.0",
			SpecKind:       SpecKindExact,
			VersionMajor:   &maj,
			VersionMinor:   &minV,
			VersionPatch:   &pat,
			HashCount:      2,
		}},
		[]ModuleDeclarationRow{{
			RepoID:           "repo-1",
			RelativePath:     "main.tf",
			LineNumber:       10,
			ModuleName:       "vpc",
			Source:           "terraform-aws-modules/vpc/aws",
			NormalizedSource: "terraform-aws-modules/vpc/aws",
			SourceKind:       ModuleSourceKindRegistry,
			RawVersion:       "5.5.0",
			SpecKind:         SpecKindExact,
			VersionMajor:     &maj,
			VersionMinor:     &minV,
			VersionPatch:     &pat,
		}},
	)
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration() error = %v", err)
	}
	if !tx.committed || tx.rolledBack {
		t.Fatalf("tx committed=%v rolledBack=%v, want committed=true rolledBack=false", tx.committed, tx.rolledBack)
	}
	if len(tx.execs) != 5 {
		t.Fatalf("exec count = %d, want 5 (1 advisory lock + 2 deletes + 2 inserts)", len(tx.execs))
	}
	if !strings.Contains(tx.execs[0], "pg_advisory_xact_lock(hashtextextended($1, 0))") {
		t.Fatalf("exec[0] = %q, want pg_advisory_xact_lock(hashtextextended($1, 0))", tx.execs[0])
	}
	for i, summary := range tx.summaries {
		if !strings.HasPrefix(summary, "terraform_catalog.") {
			t.Fatalf("summary[%d] = %q, want terraform_catalog.* prefix", i, summary)
		}
	}
}

func TestReaderEmptyScopedGrantNeverQueriesDatabase(t *testing.T) {
	t.Parallel()

	reader := NewReader(panicQueryer{})

	pPage, err := reader.ListProviders(context.Background(), ProviderFilter{Scoped: true})
	if err != nil {
		t.Fatalf("ListProviders() error = %v", err)
	}
	if len(pPage.Rows) != 0 || len(pPage.Groups) != 0 {
		t.Fatalf("ListProviders() = %+v, want empty page", pPage)
	}

	pExcl, err := reader.CountExcludedProviders(context.Background(), ProviderFilter{
		Scoped:        true,
		VersionBounds: []int{5},
	})
	if err != nil || pExcl.Total != 0 {
		t.Fatalf("CountExcludedProviders() = %+v, %v, want 0", pExcl, err)
	}

	mPage, err := reader.ListModules(context.Background(), ModuleFilter{Scoped: true})
	if err != nil {
		t.Fatalf("ListModules() error = %v", err)
	}
	if len(mPage.Rows) != 0 || len(mPage.Groups) != 0 {
		t.Fatalf("ListModules() = %+v, want empty page", mPage)
	}

	mExcl, err := reader.CountExcludedModules(context.Background(), ModuleFilter{
		Scoped:        true,
		VersionBounds: []int{5},
	})
	if err != nil || mExcl.Total != 0 {
		t.Fatalf("CountExcludedModules() = %+v, %v, want 0", mExcl, err)
	}

	counts, err := reader.ListModuleConsumerCounts(context.Background(), []string{"terraform-aws-modules/vpc/aws"}, ModuleFilter{Scoped: true})
	if err != nil || len(counts) != 0 {
		t.Fatalf("ListModuleConsumerCounts() = %+v, %v, want empty", counts, err)
	}
}
