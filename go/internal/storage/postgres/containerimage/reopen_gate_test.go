// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
)

func TestProbeContainerIdentityEpochNilDatabase(t *testing.T) {
	t.Parallel()

	_, err := ProbeContainerIdentityEpoch(context.Background(), activefacts.Env{})
	if err == nil || !strings.Contains(err.Error(), "database is required") {
		t.Fatalf("ProbeContainerIdentityEpoch(nil) error = %v, want database required", err)
	}
}

func TestProbeContainerIdentityEpochPopulatesFields(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.July, 1, 10, 0, 0, 0, time.UTC)
	database := &supportLoaderFakeDB{
		queryResponses: []supportLoaderFakeRows{{
			rows: [][]any{{int64(7), sql.NullTime{Time: observed, Valid: true}, "abc123"}},
		}},
	}
	epoch, err := ProbeContainerIdentityEpoch(context.Background(), activefacts.Env{DB: database})
	if err != nil {
		t.Fatalf("ProbeContainerIdentityEpoch() error = %v", err)
	}
	if epoch.EpochCount != 7 || epoch.EpochFingerprint != "abc123" ||
		epoch.EpochMaxObservedAt == nil || !epoch.EpochMaxObservedAt.Equal(observed) {
		t.Fatalf("epoch = %+v, want count=7 fingerprint=abc123 observed=%s", epoch, observed)
	}
}

func TestProbeContainerIdentityEpochEmptySetLeavesMaxObservedNil(t *testing.T) {
	t.Parallel()

	database := &supportLoaderFakeDB{
		queryResponses: []supportLoaderFakeRows{{
			rows: [][]any{{int64(0), sql.NullTime{}, ""}},
		}},
	}
	epoch, err := ProbeContainerIdentityEpoch(context.Background(), activefacts.Env{DB: database})
	if err != nil {
		t.Fatalf("ProbeContainerIdentityEpoch() error = %v", err)
	}
	if epoch.EpochCount != 0 || epoch.EpochFingerprint != "" || epoch.EpochMaxObservedAt != nil {
		t.Fatalf("empty epoch = %+v, want zero count/fingerprint and nil MaxObservedAt", epoch)
	}
}

func TestIdentitySnapshotProbeErrorUnwraps(t *testing.T) {
	t.Parallel()

	cause := errors.New("probe query failed")
	wrapped := IdentitySnapshotProbeError{Err: cause}
	if wrapped.Error() != cause.Error() {
		t.Fatalf("Error() = %q, want %q", wrapped.Error(), cause.Error())
	}
	if !errors.Is(wrapped, cause) {
		t.Fatalf("errors.Is(wrapped, cause) = false, want true")
	}
}

type fakeLSNFencedReader struct {
	queryers []db.Queryer
	minLSNs  []string
	attempts int
	override error
}

func (r *fakeLSNFencedReader) ReadAtOrAfterLSN(
	ctx context.Context,
	minLSN string,
	fn func(context.Context, db.Queryer) error,
) error {
	r.minLSNs = append(r.minLSNs, minLSN)
	if r.override != nil {
		return r.override
	}
	for i, q := range r.queryers {
		r.attempts++
		err := fn(ctx, q)
		if err == nil {
			return nil
		}
		if i == len(r.queryers)-1 {
			return err
		}
	}
	return nil
}

func TestProbeIdentityEpochLSNFencedRouting(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.July, 2, 11, 0, 0, 0, time.UTC)

	t.Run("routes through LSN reader on success", func(t *testing.T) {
		t.Parallel()

		primaryDB := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{{"0/ABCD1234"}}},
			},
		}
		standbyDB := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{{int64(9), sql.NullTime{Time: observed, Valid: true}, "fp-lsn"}}},
			},
		}
		reader := &fakeLSNFencedReader{queryers: []db.Queryer{standbyDB}}

		epoch, err := ProbeIdentityEpoch(context.Background(), activefacts.Env{
			DB:  primaryDB,
			LSN: reader,
		})
		if err != nil {
			t.Fatalf("ProbeIdentityEpoch() error = %v", err)
		}
		if epoch.Count != 9 || epoch.ActiveFingerprint != "fp-lsn" || !epoch.MaxObservedAt.Equal(observed) {
			t.Fatalf("epoch = %+v, want count=9 fingerprint=fp-lsn observed=%s", epoch, observed)
		}
		if reader.attempts != 1 || len(reader.minLSNs) != 1 || reader.minLSNs[0] != "0/ABCD1234" {
			t.Fatalf("reader attempts=%d minLSNs=%v, want 1 [0/ABCD1234]", reader.attempts, reader.minLSNs)
		}
	})

	t.Run("wraps primary WAL LSN lookup error", func(t *testing.T) {
		t.Parallel()

		walErr := errors.New("primary wal lsn query failed")
		primaryDB := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{queryErr: walErr},
			},
		}
		reader := &fakeLSNFencedReader{
			override: errors.New("LSN reader must not run when primary WAL lookup fails"),
		}

		_, err := ProbeIdentityEpoch(context.Background(), activefacts.Env{
			DB:  primaryDB,
			LSN: reader,
		})
		if !errors.Is(err, walErr) {
			t.Fatalf("ProbeIdentityEpoch() error = %v, want wrapped %v", err, walErr)
		}
		if len(reader.minLSNs) != 0 {
			t.Fatalf("reader minLSNs = %v, want none", reader.minLSNs)
		}
	})

	t.Run("returns probe error from LSN reader callback", func(t *testing.T) {
		t.Parallel()

		probeErr := errors.New("standby identity probe failed")
		primaryDB := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{{"0/5678"}}},
			},
		}
		standbyDB := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{queryErr: probeErr},
			},
		}
		reader := &fakeLSNFencedReader{queryers: []db.Queryer{standbyDB}}

		_, err := ProbeIdentityEpoch(context.Background(), activefacts.Env{
			DB:  primaryDB,
			LSN: reader,
		})
		if !errors.Is(err, probeErr) {
			t.Fatalf("ProbeIdentityEpoch() error = %v, want %v", err, probeErr)
		}
		if reader.attempts != 1 {
			t.Fatalf("reader attempts = %d, want 1", reader.attempts)
		}
	})

	t.Run("static snapshot bypasses LSN reader", func(t *testing.T) {
		t.Parallel()

		primaryDB := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{{int64(4), sql.NullTime{Time: observed, Valid: true}, "fp-static"}}},
			},
		}
		reader := &fakeLSNFencedReader{
			override: errors.New("LSN reader must be bypassed inside StaticSnapshot"),
		}

		epoch, err := ProbeIdentityEpoch(context.Background(), activefacts.Env{
			DB:             primaryDB,
			LSN:            reader,
			StaticSnapshot: true,
		})
		if err != nil {
			t.Fatalf("ProbeIdentityEpoch(StaticSnapshot) error = %v", err)
		}
		if epoch.Count != 4 || epoch.ActiveFingerprint != "fp-static" {
			t.Fatalf("epoch = %+v, want count=4 fingerprint=fp-static", epoch)
		}
		if len(reader.minLSNs) != 0 {
			t.Fatalf("reader minLSNs = %v, want none", reader.minLSNs)
		}
	})
}

func TestLoadIdentityFactsWithEpochSnapshot(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.July, 3, 12, 0, 0, 0, time.UTC)
	factRow := containerImageIdentitySupportFactRow("scope:snap", "sha256:snap", 1, observed)

	t.Run("loads facts and probes epoch in one repeatable-read snapshot", func(t *testing.T) {
		t.Parallel()

		database := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{factRow}},
				{rows: [][]any{{int64(1), sql.NullTime{Time: observed, Valid: true}, "fp-snap"}}},
			},
		}
		var durationCalls int
		loaded, epoch, err := LoadIdentityFactsWithEpochSnapshot(
			context.Background(),
			activefacts.Env{DB: database},
			func(d time.Duration) {
				durationCalls++
				if d < 0 {
					t.Errorf("probe duration = %v, want >= 0", d)
				}
			},
		)
		if err != nil {
			t.Fatalf("LoadIdentityFactsWithEpochSnapshot() error = %v", err)
		}
		if len(loaded) != 1 || loaded[0].ScopeID != "scope:snap" {
			t.Fatalf("loaded = %+v, want 1 fact for scope:snap", loaded)
		}
		if epoch.Count != 1 || epoch.ActiveFingerprint != "fp-snap" || !epoch.MaxObservedAt.Equal(observed) {
			t.Fatalf("epoch = %+v, want count=1 fingerprint=fp-snap observed=%s", epoch, observed)
		}
		if durationCalls != 1 {
			t.Fatalf("recordProbeDuration calls = %d, want 1", durationCalls)
		}
		if database.commitCalls != 1 || database.rollbackCalls != 0 {
			t.Fatalf("tx commit/rollback = %d/%d, want 1/0", database.commitCalls, database.rollbackCalls)
		}
	})

	t.Run("allows nil probe duration callback", func(t *testing.T) {
		t.Parallel()

		database := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{factRow}},
				{rows: [][]any{{int64(1), sql.NullTime{Time: observed, Valid: true}, "fp-nil-cb"}}},
			},
		}
		loaded, epoch, err := LoadIdentityFactsWithEpochSnapshot(
			context.Background(),
			activefacts.Env{DB: database},
			nil,
		)
		if err != nil {
			t.Fatalf("LoadIdentityFactsWithEpochSnapshot(nil cb) error = %v", err)
		}
		if len(loaded) != 1 || epoch.Count != 1 || epoch.ActiveFingerprint != "fp-nil-cb" {
			t.Fatalf("got loaded=%d epoch=%+v, want 1 fact and fp-nil-cb", len(loaded), epoch)
		}
	})

	t.Run("returns stream load error and rolls back", func(t *testing.T) {
		t.Parallel()

		loadErr := errors.New("identity stream failed")
		database := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{queryErr: loadErr},
			},
		}
		var durationCalls int
		loaded, epoch, err := LoadIdentityFactsWithEpochSnapshot(
			context.Background(),
			activefacts.Env{DB: database},
			func(time.Duration) { durationCalls++ },
		)
		if !errors.Is(err, loadErr) {
			t.Fatalf("error = %v, want wrapped %v", err, loadErr)
		}
		if loaded != nil || epoch.Count != 0 {
			t.Fatalf("got loaded=%v epoch=%+v, want nil and zero epoch", loaded, epoch)
		}
		if durationCalls != 0 {
			t.Fatalf("recordProbeDuration calls = %d, want 0 on stream failure", durationCalls)
		}
		if database.commitCalls != 0 || database.rollbackCalls != 1 {
			t.Fatalf("tx commit/rollback = %d/%d, want 0/1", database.commitCalls, database.rollbackCalls)
		}
	})

	t.Run("wraps snapshot probe error in IdentitySnapshotProbeError", func(t *testing.T) {
		t.Parallel()

		probeErr := errors.New("snapshot epoch probe failed")
		database := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{factRow}},
				{queryErr: probeErr},
			},
		}
		var durationCalls int
		loaded, epoch, err := LoadIdentityFactsWithEpochSnapshot(
			context.Background(),
			activefacts.Env{DB: database},
			func(time.Duration) { durationCalls++ },
		)
		var probeWrapper IdentitySnapshotProbeError
		if !errors.As(err, &probeWrapper) || !errors.Is(err, probeErr) {
			t.Fatalf("error = %v, want IdentitySnapshotProbeError wrapping %v", err, probeErr)
		}
		if loaded != nil || epoch.Count != 0 {
			t.Fatalf("got loaded=%v epoch=%+v, want nil and zero epoch", loaded, epoch)
		}
		if durationCalls != 1 {
			t.Fatalf("recordProbeDuration calls = %d, want 1", durationCalls)
		}
		if database.commitCalls != 0 || database.rollbackCalls != 1 {
			t.Fatalf("tx commit/rollback = %d/%d, want 0/1", database.commitCalls, database.rollbackCalls)
		}
	})

	t.Run("routes snapshot through LSN reader when configured", func(t *testing.T) {
		t.Parallel()

		primaryDB := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{{"0/9999"}}},
			},
		}
		standbyDB := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{
				{rows: [][]any{factRow}},
				{rows: [][]any{{int64(1), sql.NullTime{Time: observed, Valid: true}, "fp-standby"}}},
			},
		}
		reader := &fakeLSNFencedReader{queryers: []db.Queryer{standbyDB}}

		loaded, epoch, err := LoadIdentityFactsWithEpochSnapshot(
			context.Background(),
			activefacts.Env{DB: primaryDB, LSN: reader},
			nil,
		)
		if err != nil {
			t.Fatalf("LoadIdentityFactsWithEpochSnapshot(LSN) error = %v", err)
		}
		if len(loaded) != 1 || epoch.Count != 1 || epoch.ActiveFingerprint != "fp-standby" {
			t.Fatalf("got loaded=%d epoch=%+v, want 1 fact and fp-standby", len(loaded), epoch)
		}
		if reader.attempts != 1 || len(reader.minLSNs) != 1 || reader.minLSNs[0] != "0/9999" {
			t.Fatalf("reader attempts=%d minLSNs=%v, want 1 [0/9999]", reader.attempts, reader.minLSNs)
		}
	})
}
