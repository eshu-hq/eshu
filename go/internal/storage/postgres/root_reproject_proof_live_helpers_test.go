// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const reprojectProofScopeID = "git-repository-scope:proof/7978"

// reprojectProof is one isolated, fully bootstrapped proof schema used by root
// content/credential/ownership live proofs.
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
	if err := ApplyBootstrap(ctx, SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	return &reprojectProof{
		t: t, dsn: dsn, db: database, store: pgingestion.NewIngestionStore(SQLDB{DB: database}),
		scope: scope.IngestionScope{
			ScopeID: reprojectProofScopeID, SourceSystem: "git", ScopeKind: scope.KindRepository,
			CollectorKind: scope.CollectorGit, PartitionKey: "proof/7978",
		},
		clock:  time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second).Add(274071506 * time.Nanosecond),
		facts:  200,
		schema: schemaName,
	}
}

func ownerRefusalFile(scopeID, generationID, factID string, at time.Time, tag string) facts.Envelope {
	return facts.Envelope{
		FactID: factID, ScopeID: scopeID, GenerationID: generationID, FactKind: "file",
		StableFactKey: "file:proof/11203:" + factID, ObservedAt: at,
		Payload: map[string]any{"relative_path": factID + ".go", "owner": tag},
	}
}

func (p *reprojectProof) queryString(query string, args ...any) string {
	p.t.Helper()
	var out string
	if err := p.db.QueryRowContext(context.Background(), query, args...).Scan(&out); err != nil {
		p.t.Fatalf("query %q: %v", query, err)
	}
	return out
}
