// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var _ reducercontract.KubernetesTopologyReopenEpochProber = (*FactStore)(nil)

// TestProbeKubernetesTopologyReopenEpochMapsRow proves the probe maps the
// (count, NULL max, fingerprint) row to an epoch with a nil max observed time.
func TestProbeKubernetesTopologyReopenEpochMapsRow(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{int64(4), sql.NullTime{}, "fp-topology"}}}}}
	got, err := NewFactStore(db).ProbeKubernetesTopologyReopenEpoch(context.Background())
	if err != nil {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch() error = %v", err)
	}
	if got.EpochCount != 4 || got.EpochFingerprint != "fp-topology" || got.EpochMaxObservedAt != nil {
		t.Fatalf("epoch = %+v, want count=4 fp=fp-topology nil max", got)
	}
	if len(db.queries) != 1 || db.queries[0].query != pgshared.ProbeKubernetesTopologyReopenEpochQuery {
		t.Fatalf("queries = %+v, want exactly the topology probe", db.queries)
	}
}

type fakeEpochLSNReader struct {
	queryer db.Queryer
	err     error
}

func (f fakeEpochLSNReader) ReadAtOrAfterLSN(ctx context.Context, _ string, fn func(context.Context, db.Queryer) error) error {
	if f.err != nil {
		return f.err
	}
	return fn(ctx, f.queryer)
}

type fakeEpochErrQueryer struct {
	err error
}

func (f fakeEpochErrQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, f.err
}

func (f fakeEpochErrQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, f.err
}

func TestProbeKubernetesTopologyReopenEpochLSNReaderAndErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("wal lsn failed")
	_, err := NewFactStore(fakeEpochErrQueryer{err: sentinel}).WithLSNFencedReader(fakeEpochLSNReader{}).ProbeKubernetesTopologyReopenEpoch(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch() error = %v, want wrapped %v", err, sentinel)
	}

	standbyDB := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{int64(2), sql.NullTime{}, "fp-standby"}}}}}
	primaryDB := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{sql.NullString{String: "0/16B6A00", Valid: true}}}}}}
	got, err := NewFactStore(primaryDB).WithLSNFencedReader(fakeEpochLSNReader{queryer: standbyDB}).ProbeKubernetesTopologyReopenEpoch(context.Background())
	if err != nil {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch(standby) error = %v", err)
	}
	if got.EpochCount != 2 || got.EpochFingerprint != "fp-standby" {
		t.Fatalf("standby epoch = %+v, want count=2 fp=fp-standby", got)
	}
}
