// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package owner

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

type fakeGenericNodePropertyTarget struct {
	writeFn   func(ctx context.Context, spec generic.NodePropertyWriteSpec, rows []map[string]any, prov generic.Provenance) (int64, error)
	retractFn func(ctx context.Context, spec generic.NodePropertyRetractSpec) error
}

func (f *fakeGenericNodePropertyTarget) WriteNodePropertiesCounted(
	ctx context.Context,
	spec generic.NodePropertyWriteSpec,
	rows []map[string]any,
	prov generic.Provenance,
) (int64, error) {
	if f.writeFn != nil {
		return f.writeFn(ctx, spec, rows, prov)
	}
	return int64(len(rows)), nil
}

func (f *fakeGenericNodePropertyTarget) RetractNodeProperties(ctx context.Context, spec generic.NodePropertyRetractSpec) error {
	if f.retractFn != nil {
		return f.retractFn(ctx, spec)
	}
	return nil
}

func TestGenericNodePropertyLockedWriterLocksUIDKeyedWritesAndSumsChunks(t *testing.T) {
	t.Parallel()

	const rowCount = 1201
	rows := make([]map[string]any, 0, rowCount)
	for i := range rowCount {
		rows = append(rows, map[string]any{"uid": fmt.Sprintf("cloud:aws:ec2:%05d", i), "state": "kms_encrypted"})
	}

	beginner := &fakeChunkBeginner{}
	store := &fakeLockOnlyStore{}
	var order []string
	gate := &LockOnlyGate{
		database: beginner,
		store:    &orderRecordingLockOnlyStore{inner: store, order: &order},
	}

	var gotRows []map[string]any
	target := &fakeGenericNodePropertyTarget{
		writeFn: func(_ context.Context, spec generic.NodePropertyWriteSpec, chunk []map[string]any, prov generic.Provenance) (int64, error) {
			order = append(order, "write")
			if spec.Label != "CloudResource" || prov.ScopeID != "scope-1" {
				t.Fatalf("unexpected spec/prov: %+v / %+v", spec, prov)
			}
			gotRows = append(gotRows, chunk...)
			// Simulate one unmatched row per chunk to prove the summed count comes
			// from the underlying counted writer rather than len(rows).
			return int64(len(chunk) - 1), nil
		},
	}

	w := NewGenericNodePropertyLockedWriter(gate, target)
	spec := generic.NodePropertyWriteSpec{
		Label:            "CloudResource",
		IdentityKeys:     []string{"uid"},
		Properties:       []string{"ec2_block_device_kms_state"},
		ProvenancePrefix: "ec2_block_device_kms_",
	}
	prov := generic.Provenance{ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "rulepack/ec2_block_device_kms_posture"}
	written, err := w.WriteNodePropertiesCounted(context.Background(), spec, rows, prov)
	if err != nil {
		t.Fatalf("WriteNodePropertiesCounted() error = %v", err)
	}

	wantChunks := (rowCount + lockChunkSize - 1) / lockChunkSize
	if written != int64(rowCount-wantChunks) {
		t.Fatalf("written = %d, want %d", written, rowCount-wantChunks)
	}
	if beginner.calls() != wantChunks {
		t.Fatalf("tx count = %d, want %d", beginner.calls(), wantChunks)
	}
	if len(store.calls) != wantChunks {
		t.Fatalf("LockUIDs call count = %d, want %d", len(store.calls), wantChunks)
	}
	wantOrder := []string{"lock", "write", "lock", "write", "lock", "write"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("order = %v, want %v", order, wantOrder)
	}
	if len(gotRows) != rowCount {
		t.Fatalf("got %d rows, want %d", len(gotRows), rowCount)
	}
}

func TestGenericNodePropertyLockedWriterPassesThroughNonUIDAndEmptyAndNilGate(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeLockOnlyStore{}
	gate := &LockOnlyGate{database: beginner, store: store}

	t.Run("non-uid identity keys bypass per-uid lock", func(t *testing.T) {
		t.Parallel()
		b := &fakeChunkBeginner{}
		s := &fakeLockOnlyStore{}
		w := NewGenericNodePropertyLockedWriter(&LockOnlyGate{database: b, store: s}, &fakeGenericNodePropertyTarget{})
		spec := generic.NodePropertyWriteSpec{
			Label:            "ExternalPrincipal",
			IdentityKeys:     []string{"principal_kind", "principal_value"},
			Properties:       []string{"note"},
			ProvenancePrefix: "ext_",
		}
		n, err := w.WriteNodePropertiesCounted(context.Background(), spec, []map[string]any{{"principal_kind": "public", "principal_value": "*"}}, generic.Provenance{})
		if err != nil {
			t.Fatalf("WriteNodePropertiesCounted() error = %v", err)
		}
		if n != 1 {
			t.Fatalf("written = %d, want 1", n)
		}
		if b.calls() != 0 || len(s.calls) != 0 {
			t.Fatalf("non-uid spec opened %d tx / %d locks, want 0/0", b.calls(), len(s.calls))
		}
	})

	t.Run("empty rows bypass lock", func(t *testing.T) {
		t.Parallel()
		w := NewGenericNodePropertyLockedWriter(gate, &fakeGenericNodePropertyTarget{})
		n, err := w.WriteNodePropertiesCounted(context.Background(), generic.NodePropertyWriteSpec{IdentityKeys: []string{"uid"}}, nil, generic.Provenance{})
		if err != nil || n != 0 {
			t.Fatalf("WriteNodePropertiesCounted(empty) = (%d, %v), want (0, nil)", n, err)
		}
		if beginner.calls() != 0 {
			t.Fatalf("empty write opened %d tx, want 0", beginner.calls())
		}
	})

	t.Run("nil gate passes through", func(t *testing.T) {
		t.Parallel()
		w := NewGenericNodePropertyLockedWriter(nil, &fakeGenericNodePropertyTarget{})
		n, err := w.WriteNodePropertiesCounted(context.Background(), generic.NodePropertyWriteSpec{IdentityKeys: []string{"uid"}}, []map[string]any{{"uid": "u1"}}, generic.Provenance{})
		if err != nil || n != 1 {
			t.Fatalf("WriteNodePropertiesCounted(nil gate) = (%d, %v), want (1, nil)", n, err)
		}
	})
}

func TestGenericNodePropertyLockedWriterErrorsAndRetractForward(t *testing.T) {
	t.Parallel()

	t.Run("uid-keyed underlying error rolls back and wraps error", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("neo4j write failed")
		beginner := &fakeChunkBeginner{}
		gate := &LockOnlyGate{database: beginner, store: &fakeLockOnlyStore{}}
		w := NewGenericNodePropertyLockedWriter(gate, &fakeGenericNodePropertyTarget{
			writeFn: func(context.Context, generic.NodePropertyWriteSpec, []map[string]any, generic.Provenance) (int64, error) {
				return 0, wantErr
			},
		})
		_, err := w.WriteNodePropertiesCounted(context.Background(), generic.NodePropertyWriteSpec{IdentityKeys: []string{"uid"}}, []map[string]any{{"uid": "u1"}}, generic.Provenance{})
		if !errors.Is(err, wantErr) {
			t.Fatalf("error = %v, want %v", err, wantErr)
		}
		if len(beginner.txs) != 1 || beginner.txs[0].committed || !beginner.txs[0].rolledBack {
			t.Fatalf("tx state = %+v, want rolled back and not committed", beginner.txs)
		}
	})

	t.Run("missing uid fails closed before write", func(t *testing.T) {
		t.Parallel()
		called := false
		beginner := &fakeChunkBeginner{}
		gate := &LockOnlyGate{database: beginner, store: &fakeLockOnlyStore{}}
		w := NewGenericNodePropertyLockedWriter(gate, &fakeGenericNodePropertyTarget{
			writeFn: func(context.Context, generic.NodePropertyWriteSpec, []map[string]any, generic.Provenance) (int64, error) {
				called = true
				return 1, nil
			},
		})
		_, err := w.WriteNodePropertiesCounted(context.Background(), generic.NodePropertyWriteSpec{IdentityKeys: []string{"uid"}}, []map[string]any{{"uid": ""}}, generic.Provenance{})
		if err == nil {
			t.Fatal("expected error for blank uid row, got nil")
		}
		if called || beginner.calls() != 0 {
			t.Fatalf("called=%v tx=%d, want false/0", called, beginner.calls())
		}
	})

	t.Run("non-uid underlying error wraps error", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("non-uid write failed")
		w := NewGenericNodePropertyLockedWriter(nil, &fakeGenericNodePropertyTarget{
			writeFn: func(context.Context, generic.NodePropertyWriteSpec, []map[string]any, generic.Provenance) (int64, error) {
				return 0, wantErr
			},
		})
		_, err := w.WriteNodePropertiesCounted(context.Background(), generic.NodePropertyWriteSpec{IdentityKeys: []string{"principal_kind"}}, []map[string]any{{"principal_kind": "public"}}, generic.Provenance{})
		if !errors.Is(err, wantErr) {
			t.Fatalf("error = %v, want %v", err, wantErr)
		}
	})

	t.Run("retract forwards unwrapped and wraps error", func(t *testing.T) {
		t.Parallel()
		var gotSpec generic.NodePropertyRetractSpec
		wantSpec := generic.NodePropertyRetractSpec{Label: "CloudResource", ProvenancePrefix: "ec2_block_device_kms_", ScopeIDs: []string{"scope-1"}}
		beginner := &fakeChunkBeginner{}
		gate := &LockOnlyGate{database: beginner, store: &fakeLockOnlyStore{}}
		w := NewGenericNodePropertyLockedWriter(gate, &fakeGenericNodePropertyTarget{
			retractFn: func(_ context.Context, spec generic.NodePropertyRetractSpec) error {
				gotSpec = spec
				return nil
			},
		})
		if err := w.RetractNodeProperties(context.Background(), wantSpec); err != nil {
			t.Fatalf("RetractNodeProperties() error = %v", err)
		}
		if !reflect.DeepEqual(gotSpec, wantSpec) {
			t.Fatalf("retract spec = %+v, want %+v", gotSpec, wantSpec)
		}
		if beginner.calls() != 0 {
			t.Fatalf("retract opened %d tx, want 0", beginner.calls())
		}

		wantErr := errors.New("retract failed")
		wErr := NewGenericNodePropertyLockedWriter(gate, &fakeGenericNodePropertyTarget{
			retractFn: func(context.Context, generic.NodePropertyRetractSpec) error { return wantErr },
		})
		if err := wErr.RetractNodeProperties(context.Background(), wantSpec); !errors.Is(err, wantErr) {
			t.Fatalf("RetractNodeProperties(err) = %v, want %v", err, wantErr)
		}
	})
}
