// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"

	contentpkg "github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// TestReapStaleFingerprintsDeletesExactlyTheReadStaleSet pins the #7230 reap
// contract: each side table's stale ids come from its own set-difference read,
// are deleted in sorted chunks of staleFingerprintReapChunkSize with the
// statement for that table, and the counts and changed signal come from the
// delete results. The live tests prove the reads return the anti-join's set.
func TestReapStaleFingerprintsDeletesExactlyTheReadStaleSet(t *testing.T) {
	t.Parallel()

	bandIDs := make([][]any, 0, staleFingerprintReapChunkSize+1)
	for i := staleFingerprintReapChunkSize; i >= 0; i-- {
		bandIDs = append(bandIDs, []any{fmt.Sprintf("band-%05d", i)})
	}
	fake := &pgfake.ExecQueryer{
		FallbackRoutes: contentFakeFallbackRoutes(),
		Routes: []pgfake.Route{staleFingerprintRoute(map[string][][]any{
			staleFingerprintEntityIDsSQL:     {{"fp-c"}, {"fp-a"}, {"fp-b"}},
			staleFingerprintBandEntityIDsSQL: bandIDs,
		})},
		ExecResults: []sql.Result{
			resultWithRowsAffected{rowsAffected: 3},
			resultWithRowsAffected{rowsAffected: 64},
			resultWithRowsAffected{rowsAffected: 32},
		},
	}
	reap, err := NewContentWriter(fake).ReapStaleFingerprints(context.Background(), "repo-1")
	if err != nil {
		t.Fatalf("ReapStaleFingerprints: %v", err)
	}

	if len(fake.Execs) != 3 {
		t.Fatalf("delete statements = %d, want 3 (1 fp chunk + 2 band chunks)", len(fake.Execs))
	}
	assertReapDelete(t, fake.Execs[0], deleteWithdrawnFingerprintSQL, []string{"fp-a", "fp-b", "fp-c"})
	wantBand := make([]string, 0, staleFingerprintReapChunkSize+1)
	for i := 0; i <= staleFingerprintReapChunkSize; i++ {
		wantBand = append(wantBand, fmt.Sprintf("band-%05d", i))
	}
	assertReapDelete(t, fake.Execs[1], deleteStaleFingerprintBandsSQL, wantBand[:staleFingerprintReapChunkSize])
	assertReapDelete(t, fake.Execs[2], deleteStaleFingerprintBandsSQL, wantBand[staleFingerprintReapChunkSize:])

	want := FingerprintReap{
		StaleFingerprintEntities: 3,
		StaleBandEntities:        staleFingerprintReapChunkSize + 1,
		FingerprintRowsDeleted:   3,
		BandRowsDeleted:          96,
	}
	if reap != want || !reap.Changed() {
		t.Fatalf("reap = %+v (changed %v), want %+v (changed true)", reap, reap.Changed(), want)
	}
}

// TestReapStaleFingerprintsWithNothingStaleIssuesNoDelete proves the common
// case, every first generation included, costs two reads and no write.
func TestReapStaleFingerprintsWithNothingStaleIssuesNoDelete(t *testing.T) {
	t.Parallel()

	fake := &pgfake.ExecQueryer{Routes: contentFakeRoutes(), FallbackRoutes: contentFakeFallbackRoutes()}
	reap, err := NewContentWriter(fake).ReapStaleFingerprints(context.Background(), "repo-1")
	if err != nil {
		t.Fatalf("ReapStaleFingerprints: %v", err)
	}
	if len(fake.Execs) != 0 || len(fake.Queries) != 2 {
		t.Fatalf("statements = %d execs, %d queries; want 0 and 2", len(fake.Execs), len(fake.Queries))
	}
	if reap != (FingerprintReap{}) || reap.Changed() {
		t.Fatalf("reap = %+v, want zero and unchanged", reap)
	}
}

// TestReapStaleFingerprintsReportsUnchangedWhenDeletesRemoveNothing keeps the
// #6837 trigger honest: stale ids that no longer match a row are not a change.
func TestReapStaleFingerprintsReportsUnchangedWhenDeletesRemoveNothing(t *testing.T) {
	t.Parallel()

	fake := &pgfake.ExecQueryer{
		FallbackRoutes: contentFakeFallbackRoutes(),
		Routes:         []pgfake.Route{staleFingerprintRoute(map[string][][]any{staleFingerprintEntityIDsSQL: {{"fp-a"}}})},
		ExecResults:    []sql.Result{resultWithRowsAffected{rowsAffected: 0}},
	}
	reap, err := NewContentWriter(fake).ReapStaleFingerprints(context.Background(), "repo-1")
	if err != nil {
		t.Fatalf("ReapStaleFingerprints: %v", err)
	}
	if reap.StaleFingerprintEntities != 1 || reap.Changed() {
		t.Fatalf("reap = %+v (changed %v), want 1 stale id and unchanged", reap, reap.Changed())
	}
}

// TestContentWriterLogsFingerprintReapCounts proves an operator can see what
// the reap found and removed on the reap_stale_fingerprints stage line.
func TestContentWriterLogsFingerprintReapCounts(t *testing.T) {
	t.Parallel()

	fake := &pgfake.ExecQueryer{
		FallbackRoutes: contentFakeFallbackRoutes(),
		Routes:         []pgfake.Route{staleFingerprintRoute(map[string][][]any{staleFingerprintBandEntityIDsSQL: {{"gone-1"}, {"gone-2"}}})},
	}
	var logs bytes.Buffer
	writer := NewContentWriter(withTransactions(fake))
	writer.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	mat := contentpkg.Materialization{
		RepoID:  "repo-1",
		Records: []contentpkg.Record{{Path: "main.go", Body: "package main\n"}},
	}
	if _, err := writer.Write(context.Background(), mat); err != nil {
		t.Fatalf("Write: %v", err)
	}
	var line string
	for _, candidate := range strings.Split(logs.String(), "\n") {
		if strings.Contains(candidate, `"stage":"reap_stale_fingerprints"`) {
			line = candidate
		}
	}
	for _, want := range []string{
		`"stale_fingerprint_entities":0`,
		`"stale_band_entities":2`,
		`"fingerprint_rows_deleted":0`,
		`"band_rows_deleted":1`,
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("reap_stale_fingerprints stage log missing %s: %q", want, line)
		}
	}
}

func assertReapDelete(t *testing.T, exec pgfake.ExecCall, wantQuery string, wantIDs []string) {
	t.Helper()
	if exec.Query != wantQuery {
		t.Fatalf("delete query = %.80q, want %.80q", exec.Query, wantQuery)
	}
	if len(exec.Args) != 2 || exec.Args[0] != "repo-1" {
		t.Fatalf("delete args = %v, want repo-1 and an id array", exec.Args)
	}
	got, ok := exec.Args[1].(array.StringArray)
	if !ok || !slices.Equal([]string(got), wantIDs) {
		t.Fatalf("delete ids = %d (%T), want %d sorted ids", len(got), exec.Args[1], len(wantIDs))
	}
}

func TestFingerprintReapChangedChecksEachCounter(t *testing.T) {
	t.Parallel()

	if (FingerprintReap{}).Changed() {
		t.Fatal("zero FingerprintReap reported Changed() = true")
	}
	if !(FingerprintReap{FingerprintRowsDeleted: 1}).Changed() {
		t.Fatal("FingerprintRowsDeleted=1 reported Changed() = false")
	}
	if !(FingerprintReap{BandRowsDeleted: 1}).Changed() {
		t.Fatal("BandRowsDeleted=1 reported Changed() = false")
	}
}

func TestReapStaleFingerprintsWrapsReadAndDeleteErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("reap boom")
	cases := []struct {
		name  string
		setup func() *pgfake.ExecQueryer
		want  string
	}{
		{
			name: "read fingerprint ids",
			setup: func() *pgfake.ExecQueryer {
				return &pgfake.ExecQueryer{
					QueryResponses: []pgfake.Rows{{FailWith: sentinel}},
				}
			},
			want: "read stale code_function_fingerprint entities",
		},
		{
			name: "delete fingerprint ids",
			setup: func() *pgfake.ExecQueryer {
				return &pgfake.ExecQueryer{
					Routes:     []pgfake.Route{staleFingerprintRoute(map[string][][]any{staleFingerprintEntityIDsSQL: {{"fp-a"}}})},
					ExecErrors: []error{sentinel},
				}
			},
			want: "reap 1 stale code_function_fingerprint entities",
		},
		{
			name: "read band ids",
			setup: func() *pgfake.ExecQueryer {
				return &pgfake.ExecQueryer{
					QueryResponses: []pgfake.Rows{{}, {FailWith: sentinel}},
				}
			},
			want: "read stale code_fingerprint_band entities",
		},
		{
			name: "delete band ids",
			setup: func() *pgfake.ExecQueryer {
				return &pgfake.ExecQueryer{
					Routes:     []pgfake.Route{staleFingerprintRoute(map[string][][]any{staleFingerprintBandEntityIDsSQL: {{"band-a"}}})},
					ExecErrors: []error{sentinel},
				}
			},
			want: "reap 1 stale code_fingerprint_band entities",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reap, err := NewContentWriter(tc.setup()).ReapStaleFingerprints(context.Background(), "repo-1")
			if err == nil || !errors.Is(err, sentinel) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want wrapped sentinel with %q", err, tc.want)
			}
			if reap != (FingerprintReap{}) {
				t.Fatalf("reap = %+v, want zero on error", reap)
			}
		})
	}
}
