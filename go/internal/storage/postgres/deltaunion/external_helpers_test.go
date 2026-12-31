// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type fakeQueryCall struct {
	query string
	args  []any
}

type fakeExecQueryer struct {
	queries        []fakeQueryCall
	queryResponses []queueFakeRows
}

func (f *fakeExecQueryer) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, nil
}

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &fakeExecTx{inner: f}, nil
}

type fakeExecTx struct {
	inner *fakeExecQueryer
}

func (tx *fakeExecTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.inner.ExecContext(ctx, query, args...)
}

func (tx *fakeExecTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.inner.QueryContext(ctx, query, args...)
}

func (tx *fakeExecTx) Commit() error   { return nil }
func (tx *fakeExecTx) Rollback() error { return nil }

func (f *fakeExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, fakeQueryCall{query: query, args: append([]any(nil), args...)})
	if len(f.queryResponses) == 0 {
		return &queueFakeRows{}, nil
	}
	resp := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if resp.err != nil {
		return nil, resp.err
	}
	return &resp, nil
}

type queueFakeRows struct {
	rows  [][]any
	err   error
	index int
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *int:
			switch value := row[i].(type) {
			case int:
				*target = value
			case int64:
				*target = int(value)
			default:
				return fmt.Errorf("row[%d] type = %T, want int or int64", i, row[i])
			}
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *queueFakeRows) Err() error   { return nil }
func (r *queueFakeRows) Close() error { return nil }

type recordingCanonicalWriter struct {
	calls []canonical.CanonicalMaterialization
}

func (w *recordingCanonicalWriter) Write(_ context.Context, mat canonical.CanonicalMaterialization) error {
	w.calls = append(w.calls, mat)
	return nil
}

type reprojectProof struct {
	t      *testing.T
	dsn    string
	db     *sql.DB
	store  pgingestion.IngestionStore
	scope  scope.IngestionScope
	clock  time.Time
	facts  int
	schema string
}

func openReprojectProof(t *testing.T) *reprojectProof {
	t.Helper()
	baseDSN := os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN")
	if baseDSN == "" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database")
	}
	ctx := context.Background()
	admin, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	postgresproof.InstallTrigramExtension(ctx, t, admin)
	schemaName := fmt.Sprintf("proof_7978_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
		_ = admin.Close()
	})
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schemaName+",public")
	parsed.RawQuery = query.Encode()
	dsn := parsed.String()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open proof schema: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	return &reprojectProof{
		t: t, dsn: dsn, db: database, store: pgingestion.NewIngestionStore(postgres.SQLDB{DB: database}),
		scope: scope.IngestionScope{
			ScopeID: "git-repository-scope:proof/7978", SourceSystem: "git", ScopeKind: scope.KindRepository,
			CollectorKind: scope.CollectorGit, PartitionKey: "proof/7978",
		},
		clock:  time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second).Add(274071506 * time.Nanosecond),
		facts:  200,
		schema: schemaName,
	}
}

type pgTestContentFile struct {
	relativePath string
	body         string
	digest       string
	language     string
	commitSHA    string
}

type pgTestContentEntity struct {
	entityID     string
	relativePath string
	entityType   string
	entityName   string
	startLine    int
	endLine      int
	language     string
	sourceCache  string
	indexedAt    time.Time
}

func pgTestFactEnvelope(
	factKind, scopeID, generationID string,
	observedAt time.Time,
	factKey string,
	payload map[string]any,
	sourceURI string,
) facts.Envelope {
	return facts.Envelope{
		FactID: facts.StableID(
			"GoGitCollectorFact",
			map[string]any{
				"fact_key":      factKey,
				"fact_kind":     factKind,
				"generation_id": generationID,
				"scope_id":      scopeID,
			},
		),
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         factKind,
		StableFactKey:    factKey,
		CollectorKind:    "git",
		SourceConfidence: facts.SourceConfidenceObserved,
		ObservedAt:       observedAt,
		Payload:          payload,
		SourceRef: facts.Ref{
			SourceSystem:   "git",
			ScopeID:        scopeID,
			GenerationID:   generationID,
			FactKey:        factKey,
			SourceURI:      sourceURI,
			SourceRecordID: factKey,
		},
	}
}

func pgTestRepositoryFactEnvelope(
	repoPath string,
	repo repositoryidentity.Metadata,
	sourceRunID, scopeID, generationID string,
	observedAt time.Time,
	parsedFileCount int,
	defaultBranch string,
	delta bool,
	deltaRelativePaths, deltaDeletedRelativePaths []string,
) facts.Envelope {
	payload := map[string]any{
		"graph_id":          repo.ID,
		"graph_kind":        "repository",
		"name":              repo.Name,
		"repo_id":           repo.ID,
		"parsed_file_count": fmt.Sprintf("%d", parsedFileCount),
		"is_dependency":     false,
	}
	if repo.RepoSlug != "" {
		payload["repo_slug"] = repo.RepoSlug
	}
	if repo.RemoteURL != "" {
		payload["remote_url"] = repo.RemoteURL
	}
	if repo.LocalPath != "" {
		payload["local_path"] = repo.LocalPath
	}
	if defaultBranch != "" {
		payload["default_branch"] = defaultBranch
	}
	if delta {
		payload["delta_generation"] = true
		payload["delta_relative_paths"] = append([]string(nil), deltaRelativePaths...)
		payload["delta_deleted_relative_paths"] = append([]string(nil), deltaDeletedRelativePaths...)
	}
	if strings.TrimSpace(sourceRunID) != "" {
		payload["source_run_id"] = sourceRunID
	}
	return pgTestFactEnvelope("repository", scopeID, generationID, observedAt, "repository:"+repo.ID, payload, repoPath)
}

func pgTestFileFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	fileData map[string]any,
) facts.Envelope {
	filePath, _ := fileData["path"].(string)
	relativePath := strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(filePath, repoPath)), "/")
	payload := map[string]any{
		"graph_id":         repoID + ":" + relativePath,
		"graph_kind":       "file",
		"repo_id":          repoID,
		"relative_path":    relativePath,
		"parsed_file_data": fileData,
		"is_dependency":    false,
	}
	if lang, _ := fileData["language"].(string); lang != "" {
		payload["language"] = lang
	}
	return pgTestFactEnvelope("file", scopeID, generationID, observedAt, "file:"+repoID+":"+relativePath, payload, filePath)
}

func pgTestContentFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	snap pgTestContentFile,
) facts.Envelope {
	payload := map[string]any{
		"content_path":   snap.relativePath,
		"content_body":   snap.body,
		"content_digest": snap.digest,
		"repo_id":        repoID,
	}
	if snap.language != "" {
		payload["language"] = snap.language
	}
	if snap.commitSHA != "" {
		payload["commit_sha"] = snap.commitSHA
	}
	return pgTestFactEnvelope(
		"content",
		scopeID,
		generationID,
		observedAt,
		"content:"+repoID+":"+snap.relativePath,
		payload,
		filepath.Join(repoPath, filepath.FromSlash(snap.relativePath)),
	)
}

func pgTestContentEntityFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	snap pgTestContentEntity,
) facts.Envelope {
	payload := map[string]any{
		"graph_id":      snap.entityID,
		"graph_kind":    "content_entity",
		"entity_id":     snap.entityID,
		"repo_id":       repoID,
		"relative_path": snap.relativePath,
		"entity_type":   snap.entityType,
		"entity_name":   snap.entityName,
		"start_line":    snap.startLine,
		"end_line":      snap.endLine,
		"language":      snap.language,
		"source_cache":  snap.sourceCache,
		"indexed_at":    snap.indexedAt.UTC().Format(time.RFC3339Nano),
	}
	return pgTestFactEnvelope(
		"content_entity",
		scopeID,
		generationID,
		observedAt,
		"content_entity:"+snap.entityID,
		payload,
		filepath.Join(repoPath, filepath.FromSlash(snap.relativePath)),
	)
}
