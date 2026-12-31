// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestWarnIfPreSBTRepairHopSkipped(t *testing.T) {
	buf := logging.CaptureStandardLogger(t)

	t.Run("warns when pre-8961 v2 marker lacks sbt repair marker", func(t *testing.T) {
		buf.Reset()
		q := &singleBoolQueryStub{hasRow: true, val: true}
		if err := warnIfPreSBTRepairHopSkipped(context.Background(), q); err != nil {
			t.Fatalf("warnIfPreSBTRepairHopSkipped() error = %v", err)
		}
		if !strings.Contains(buf.String(), "event_name=package_manifest_consumption_keys.sbt_repair.upgrade_hop_skipped") {
			t.Fatalf("log = %q, want upgrade_hop_skipped warning", buf.String())
		}
		if len(q.args) != 3 || q.args[0] != PackageManifestConsumptionKeyBackfillMarker || q.args[1] != packageManifestConsumptionKeySBTRepairCutoffRFC3339 || q.args[2] != retiredSBTRepairMarkerName {
			t.Fatalf("args = %v, want [v2 cutoff sbt_v1]", q.args)
		}
	})

	t.Run("silent when hop not skipped or no rows returned", func(t *testing.T) {
		for _, stub := range []*singleBoolQueryStub{
			{hasRow: true, val: false},
			{hasRow: false},
		} {
			buf.Reset()
			if err := warnIfPreSBTRepairHopSkipped(context.Background(), stub); err != nil {
				t.Fatalf("warnIfPreSBTRepairHopSkipped() error = %v", err)
			}
			if buf.Len() != 0 {
				t.Fatalf("unexpected log %q", buf.String())
			}
		}
	})

	t.Run("wraps query and scan errors and returns false", func(t *testing.T) {
		sentinel := errors.New("db down")
		if skipped, err := packageManifestConsumptionKeyPreSBTRepairHopSkipped(context.Background(), &singleBoolQueryStub{queryErr: sentinel}); skipped || !errors.Is(err, sentinel) {
			t.Fatalf("query error = (%v, %v), want (false, wrapped %v)", skipped, err, sentinel)
		}
		if skipped, err := packageManifestConsumptionKeyPreSBTRepairHopSkipped(context.Background(), &singleBoolQueryStub{hasRow: true, scanErr: sentinel}); skipped || !errors.Is(err, sentinel) {
			t.Fatalf("scan error = (%v, %v), want (false, wrapped %v)", skipped, err, sentinel)
		}
		if err := warnIfPreSBTRepairHopSkipped(context.Background(), &singleBoolQueryStub{queryErr: sentinel}); !errors.Is(err, sentinel) {
			t.Fatalf("warn query error = %v, want wrapped %v", err, sentinel)
		}
	})
}

func TestPackageManifestConsumptionKeyBackfillRunReadyAndQueryError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("ready probe failed")
	if err := (PackageManifestConsumptionKeyBackfill{}).Run(context.Background(), &backfillRunStubDB{queryErr: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("Run(ready error) = %v, want wrapped %v", err, sentinel)
	}
	stub := &backfillRunStubDB{ready: true}
	if err := (PackageManifestConsumptionKeyBackfill{}).Run(context.Background(), stub); err != nil {
		t.Fatalf("Run(ready) = %v, want nil", err)
	}
	if stub.queries != 2 {
		t.Fatalf("Run(ready) queries = %d, want 2 (ready + pre-sbt hop check)", stub.queries)
	}
}

type backfillRunStubDB struct {
	ready    bool
	queryErr error
	queries  int
}

func (d *backfillRunStubDB) Begin(context.Context) (db.Transaction, error) {
	return nil, errors.New("Begin must not be called")
}

func (d *backfillRunStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("ExecContext must not be called")
}

func (d *backfillRunStubDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	d.queries++
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	if d.queries == 1 {
		return &singleBoolRowsStub{hasRow: true, val: d.ready}, nil
	}
	return &singleBoolRowsStub{hasRow: true, val: false}, nil
}

type singleBoolQueryStub struct {
	args     []any
	hasRow   bool
	val      bool
	queryErr error
	scanErr  error
}

func (s *singleBoolQueryStub) QueryContext(_ context.Context, _ string, args ...any) (db.Rows, error) {
	s.args = append([]any(nil), args...)
	if s.queryErr != nil {
		return nil, s.queryErr
	}
	return &singleBoolRowsStub{hasRow: s.hasRow, val: s.val, scanErr: s.scanErr}, nil
}

type singleBoolRowsStub struct {
	hasRow  bool
	read    bool
	val     bool
	scanErr error
}

func (r *singleBoolRowsStub) Next() bool {
	if r.read || !r.hasRow {
		return false
	}
	r.read = true
	return true
}

func (r *singleBoolRowsStub) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*bool) = r.val
	return nil
}

func (r *singleBoolRowsStub) Err() error   { return nil }
func (r *singleBoolRowsStub) Close() error { return nil }
