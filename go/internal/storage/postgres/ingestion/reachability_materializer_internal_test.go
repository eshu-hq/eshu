// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"errors"
	"fmt"
	"testing"

	iacreachability "github.com/eshu-hq/eshu/go/internal/contract/iac/reachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var errIaCReachStub = errors.New("iac reachability stub sentinel")

type iaCReachStubRows struct {
	data     [][]any
	scanErr  error
	err      error
	closeErr error
	onScan   func()
	index    int
	closes   int
}

func (r *iaCReachStubRows) Next() bool { return r.index < len(r.data) }

func (r *iaCReachStubRows) Scan(dest ...any) error {
	if r.onScan != nil {
		r.onScan()
	}
	if r.scanErr != nil {
		// Advance past the failing row so a caller that swallows the scan
		// error still terminates instead of re-scanning the same row.
		r.index++
		return r.scanErr
	}
	if r.index >= len(r.data) {
		return errors.New("iac reach stub: scan without row")
	}
	row := r.data[r.index]
	if len(dest) != len(row) {
		return fmt.Errorf("iac reach stub: dest count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		target, ok := dest[i].(*string)
		if !ok {
			return fmt.Errorf("iac reach stub: dest[%d] type = %T, want *string", i, dest[i])
		}
		value, ok := row[i].(string)
		if !ok {
			return fmt.Errorf("iac reach stub: row[%d] type = %T, want string", i, row[i])
		}
		*target = value
	}
	r.index++
	return nil
}

func (r *iaCReachStubRows) Err() error { return r.err }

func (r *iaCReachStubRows) Close() error {
	r.closes++
	return r.closeErr
}

type iaCReachStubResponse struct {
	rows *iaCReachStubRows
	err  error
}

type iaCReachStubQueryer struct {
	responses []iaCReachStubResponse
	queries   []string
}

func (q *iaCReachStubQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	if len(q.responses) == 0 {
		return nil, fmt.Errorf("iac reach stub: unexpected query: %s", query)
	}
	response := q.responses[0]
	q.responses = q.responses[1:]
	if response.err != nil {
		return nil, response.err
	}
	return response.rows, nil
}

const iaCReachRepoID = "repository:r_local"

func iaCReachGens() map[string]backfill.RepositoryGenerationIdentity {
	return map[string]backfill.RepositoryGenerationIdentity{
		iaCReachRepoID: {RepoID: iaCReachRepoID, ScopeID: "scope-local", GenerationID: "gen-local"},
	}
}

func iaCReachStream() *iacreachability.StreamAnalyzer {
	return iacreachability.NewStreamAnalyzer(iacreachability.Options{
		IncludeAmbiguous: true,
		Repos:            map[string]iacreachability.RepoMetadata{},
	})
}

func iaCReachFinalizeReachability(t *testing.T, stream *iacreachability.StreamAnalyzer, artifactPath string) iacreachability.Reachability {
	t.Helper()

	rows, err := stream.Finalize(context.Background())
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	for _, row := range rows {
		if row.ArtifactPath == artifactPath {
			return row.Reachability
		}
	}
	t.Fatalf("Finalize() rows = %+v, want artifact %q", rows, artifactPath)
	return ""
}

func TestDiscoverActiveIaCContentPathsGuardsAndErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("nil queryer", func(t *testing.T) {
		t.Parallel()
		count, hasCompose, err := discoverActiveIaCContentPaths(ctx, nil, iaCReachGens(), iaCReachStream())
		if count != 0 || hasCompose || err != nil {
			t.Fatalf("discover(nil) = (%d, %v, %v), want (0, false, nil)", count, hasCompose, err)
		}
	})

	t.Run("empty generations", func(t *testing.T) {
		t.Parallel()
		queryer := &iaCReachStubQueryer{}
		count, hasCompose, err := discoverActiveIaCContentPaths(ctx, queryer, nil, iaCReachStream())
		if count != 0 || hasCompose || err != nil {
			t.Fatalf("discover(empty) = (%d, %v, %v), want (0, false, nil)", count, hasCompose, err)
		}
		if len(queryer.queries) != 0 {
			t.Fatalf("queries = %d, want 0", len(queryer.queries))
		}
	})

	t.Run("query error", func(t *testing.T) {
		t.Parallel()
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{err: errIaCReachStub}}}
		count, hasCompose, err := discoverActiveIaCContentPaths(ctx, queryer, iaCReachGens(), iaCReachStream())
		if count != 0 || hasCompose || !errors.Is(err, errIaCReachStub) {
			t.Fatalf("discover(query err) = (%d, %v, %v), want (0, false, sentinel)", count, hasCompose, err)
		}
	})

	t.Run("scan error", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: [][]any{{iaCReachRepoID, "main.tf"}}, scanErr: errIaCReachStub}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		count, hasCompose, err := discoverActiveIaCContentPaths(ctx, queryer, iaCReachGens(), iaCReachStream())
		if count != 0 || hasCompose || !errors.Is(err, errIaCReachStub) {
			t.Fatalf("discover(scan err) = (%d, %v, %v), want (0, false, sentinel)", count, hasCompose, err)
		}
	})

	t.Run("rows err", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: [][]any{{iaCReachRepoID, "modules/vpc/main.tf"}}, err: errIaCReachStub}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		count, hasCompose, err := discoverActiveIaCContentPaths(ctx, queryer, iaCReachGens(), iaCReachStream())
		if count != 0 || hasCompose || !errors.Is(err, errIaCReachStub) {
			t.Fatalf("discover(rows err) = (%d, %v, %v), want (0, false, sentinel)", count, hasCompose, err)
		}
	})

	t.Run("inactive and irrelevant skipped compose detected", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: [][]any{
			{"repository:inactive", "modules/vpc/main.tf"},
			{iaCReachRepoID, "README.md"},
			{iaCReachRepoID, "modules/vpc/main.tf"},
			{iaCReachRepoID, "docker-compose.yaml"},
		}}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		count, hasCompose, err := discoverActiveIaCContentPaths(ctx, queryer, iaCReachGens(), iaCReachStream())
		if count != 1 || !hasCompose || err != nil {
			t.Fatalf("discover(mixed) = (%d, %v, %v), want (1, true, nil)", count, hasCompose, err)
		}
	})
}

const iaCReachComposeWeb = "services:\n  web:\n    image: nginx\n# docker compose up web\n"

func TestStreamActiveIaCContentFilesErrors(t *testing.T) {
	t.Parallel()

	validTF := [][]any{{iaCReachRepoID, "modules/vpc/main.tf", "resource \"null_resource\" \"vpc\" {}\n"}}

	t.Run("pre-cancelled context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		queryer := &iaCReachStubQueryer{}
		needs, err := streamActiveIaCContentFiles(ctx, queryer, iaCReachGens(), iaCReachStream(), false)
		if needs || !errors.Is(err, context.Canceled) {
			t.Fatalf("stream(cancelled) = (%v, %v), want (false, context.Canceled)", needs, err)
		}
		if len(queryer.queries) != 0 {
			t.Fatalf("queries = %d, want 0", len(queryer.queries))
		}
	})

	t.Run("query error", func(t *testing.T) {
		t.Parallel()
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{err: errIaCReachStub}}}
		needs, err := streamActiveIaCContentFiles(context.Background(), queryer, iaCReachGens(), iaCReachStream(), false)
		if needs || !errors.Is(err, errIaCReachStub) {
			t.Fatalf("stream(query err) = (%v, %v), want (false, sentinel)", needs, err)
		}
	})

	t.Run("scan error", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: validTF, scanErr: errIaCReachStub}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		needs, err := streamActiveIaCContentFiles(context.Background(), queryer, iaCReachGens(), iaCReachStream(), false)
		if needs || !errors.Is(err, errIaCReachStub) {
			t.Fatalf("stream(scan err) = (%v, %v), want (false, sentinel)", needs, err)
		}
		if rows.closes == 0 {
			t.Fatal("stream(scan err) never closed rows, want deferred close")
		}
	})

	t.Run("add file error", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		rows := &iaCReachStubRows{data: validTF, onScan: cancel}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		needs, err := streamActiveIaCContentFiles(ctx, queryer, iaCReachGens(), iaCReachStream(), false)
		if needs || !errors.Is(err, context.Canceled) {
			t.Fatalf("stream(add err) = (%v, %v), want (false, context.Canceled)", needs, err)
		}
	})

	t.Run("rows err", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: validTF, err: errIaCReachStub}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		needs, err := streamActiveIaCContentFiles(context.Background(), queryer, iaCReachGens(), iaCReachStream(), false)
		if needs || !errors.Is(err, errIaCReachStub) {
			t.Fatalf("stream(rows err) = (%v, %v), want (false, sentinel)", needs, err)
		}
	})

	t.Run("close error", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: validTF, closeErr: errIaCReachStub}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		needs, err := streamActiveIaCContentFiles(context.Background(), queryer, iaCReachGens(), iaCReachStream(), false)
		if needs || !errors.Is(err, errIaCReachStub) {
			t.Fatalf("stream(close err) = (%v, %v), want (false, sentinel)", needs, err)
		}
	})

	t.Run("inactive and irrelevant skipped", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: [][]any{
			{"repository:inactive", "modules/vpc/main.tf", "resource \"null_resource\" \"vpc\" {}\n"},
			{iaCReachRepoID, "README.md", "# docker compose up web\n"},
		}}
		stream := iaCReachStream()
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		needs, err := streamActiveIaCContentFiles(context.Background(), queryer, iaCReachGens(), stream, true)
		if needs || err != nil {
			t.Fatalf("stream(skipped) = (%v, %v), want (false, nil)", needs, err)
		}
		finalized, err := stream.Finalize(context.Background())
		if err != nil || len(finalized) != 0 {
			t.Fatalf("Finalize(skipped) = (%v, %v), want no rows", finalized, err)
		}
	})

	t.Run("deferred compose query error", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: [][]any{{iaCReachRepoID, "docker-compose.yaml", iaCReachComposeWeb}}}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{
			{rows: rows},
			{err: errIaCReachStub},
		}}
		needs, err := streamActiveIaCContentFiles(context.Background(), queryer, iaCReachGens(), iaCReachStream(), true)
		if needs || !errors.Is(err, errIaCReachStub) {
			t.Fatalf("stream(deferred err) = (%v, %v), want (false, sentinel)", needs, err)
		}
		if len(queryer.queries) != 2 {
			t.Fatalf("queries = %d, want 2 (pass 2 + deferred re-read)", len(queryer.queries))
		}
	})

	// With hasCompose=false a compose file that issues docker compose commands
	// must be added immediately, never deferred: the && guard is load-bearing.
	t.Run("no compose corpus adds compose file immediately", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: [][]any{{iaCReachRepoID, "docker-compose.yaml", iaCReachComposeWeb}}}
		stream := iaCReachStream()
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		needs, err := streamActiveIaCContentFiles(context.Background(), queryer, iaCReachGens(), stream, false)
		if needs || err != nil {
			t.Fatalf("stream(immediate) = (%v, %v), want (false, nil)", needs, err)
		}
		if len(queryer.queries) != 1 {
			t.Fatalf("queries = %d, want 1 (no deferred re-read)", len(queryer.queries))
		}
		if got := iaCReachFinalizeReachability(t, stream, "services/web"); got != iacreachability.ReachabilityUsed {
			t.Fatalf("services/web reachability = %q, want used", got)
		}
	})

	// A hyphenated docker-compose command in an early-streaming compose file
	// must defer until the service it names (defined later) is discovered.
	t.Run("hyphenated compose command deferred until services known", func(t *testing.T) {
		t.Parallel()
		early := "services:\n  web:\n    image: nginx\n# docker-compose up api\n"
		late := "services:\n  api:\n    image: nginx\n"
		rows := &iaCReachStubRows{data: [][]any{
			{iaCReachRepoID, "docker-compose.yaml", early},
			{iaCReachRepoID, "compose.yaml", late},
		}}
		reread := &iaCReachStubRows{data: [][]any{
			{iaCReachRepoID, "docker-compose.yaml", early},
		}}
		stream := iaCReachStream()
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}, {rows: reread}}}
		needs, err := streamActiveIaCContentFiles(context.Background(), queryer, iaCReachGens(), stream, true)
		if needs || err != nil {
			t.Fatalf("stream(hyphen deferred) = (%v, %v), want (false, nil)", needs, err)
		}
		if len(queryer.queries) != 2 {
			t.Fatalf("queries = %d, want 2 (pass 2 + deferred re-read)", len(queryer.queries))
		}
		if got := iaCReachFinalizeReachability(t, stream, "services/api"); got != iacreachability.ReachabilityUsed {
			t.Fatalf("services/api reachability = %q, want used", got)
		}
	})
}

func TestAddDeferredIaCComposeFilesErrors(t *testing.T) {
	t.Parallel()

	deferred := []deferredComposeRef{{repoID: iaCReachRepoID, relativePath: "docker-compose.yaml"}}
	valid := [][]any{{iaCReachRepoID, "docker-compose.yaml", iaCReachComposeWeb}}

	t.Run("query error", func(t *testing.T) {
		t.Parallel()
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{err: errIaCReachStub}}}
		err := addDeferredIaCComposeFiles(context.Background(), queryer, iaCReachGens(), iaCReachStream(), deferred)
		if !errors.Is(err, errIaCReachStub) {
			t.Fatalf("addDeferred(query err) = %v, want sentinel", err)
		}
	})

	t.Run("scan error", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: valid, scanErr: errIaCReachStub}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		err := addDeferredIaCComposeFiles(context.Background(), queryer, iaCReachGens(), iaCReachStream(), deferred)
		if !errors.Is(err, errIaCReachStub) {
			t.Fatalf("addDeferred(scan err) = %v, want sentinel", err)
		}
	})

	t.Run("rows err after successful add", func(t *testing.T) {
		t.Parallel()
		rows := &iaCReachStubRows{data: valid, err: errIaCReachStub}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		err := addDeferredIaCComposeFiles(context.Background(), queryer, iaCReachGens(), iaCReachStream(), deferred)
		if !errors.Is(err, errIaCReachStub) {
			t.Fatalf("addDeferred(rows err) = %v, want sentinel", err)
		}
	})

	t.Run("add file error", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		rows := &iaCReachStubRows{data: valid, onScan: cancel}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		err := addDeferredIaCComposeFiles(ctx, queryer, iaCReachGens(), iaCReachStream(), deferred)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("addDeferred(add err) = %v, want context.Canceled", err)
		}
	})

	t.Run("inactive and irrelevant skipped", func(t *testing.T) {
		t.Parallel()
		stream := iaCReachStream()
		stream.DiscoverComposeFile(iacreachability.File{
			RepoID:       iaCReachRepoID,
			RelativePath: "docker-compose.yaml",
			Content:      "services:\n  web:\n    image: nginx\n",
		})
		rows := &iaCReachStubRows{data: [][]any{
			{"repository:inactive", "docker-compose.yaml", iaCReachComposeWeb},
			{iaCReachRepoID, "README.md", "# docker compose up web\n"},
		}}
		queryer := &iaCReachStubQueryer{responses: []iaCReachStubResponse{{rows: rows}}}
		err := addDeferredIaCComposeFiles(context.Background(), queryer, iaCReachGens(), stream, deferred)
		if err != nil {
			t.Fatalf("addDeferred(skipped) = %v, want nil", err)
		}
		if got := iaCReachFinalizeReachability(t, stream, "services/web"); got == iacreachability.ReachabilityUsed {
			t.Fatalf("services/web reachability = %q, want not used (skipped rows must not add references)", got)
		}
	})
}
