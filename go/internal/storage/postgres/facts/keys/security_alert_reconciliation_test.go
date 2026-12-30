// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestSecurityAlertReconciliationKeysAndConvergence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if err := RefreshSecurityAlertReconciliationKeys(ctx, nil, nil); err != nil {
		t.Fatalf("nil error = %v", err)
	}
	if rows := SecurityAlertReconciliationKeyRows(nil); rows != nil {
		t.Fatalf("nil rows = %v", rows)
	}
	if err := insertSecurityAlertReconciliationKeyBatch(ctx, &fakeKeyExecQueryer{}, nil); err != nil {
		t.Fatalf("empty batch error = %v", err)
	}
	if err := RefreshSecurityAlertReconciliationKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{{FactID: " "}}); err != nil {
		t.Fatalf("blank fact ID error = %v", err)
	}

	kind := SecurityAlertReconciliationFactKinds[0]
	env := facts.Envelope{
		FactID:       "sa-1",
		ScopeID:      "scope-sa",
		GenerationID: "gen-sa",
		FactKind:     kind,
		Payload: map[string]any{
			"repository_id": " repo-1 ",
			"package_id":    true,
			"cve_ids":       []any{"CVE-2026-0001"},
			"cve_id":        json.Number("2026"),
			"ghsa_ids":      map[string]any{"GHSA-1": true},
			"advisory_id":   float64(7),
		},
	}
	// Non-JSON typed map[string]string / []string values are ignored under the
	// ?| parity contract (only []any and map[string]any contribute exist keys);
	// scalar float32/int64 fields still coerce like payload->>.
	nonJSONAndScalars := facts.Envelope{
		FactID:       "sa-2",
		ScopeID:      "scope-sa",
		GenerationID: "gen-sa",
		FactKind:     kind,
		Payload: map[string]any{
			"cve_ids":     map[string]string{"CVE-1": "x"},
			"ghsa_ids":    []string{"GHSA-2"},
			"advisory_id": float32(2),
			"package_id":  int64(99),
		},
	}
	tomb := facts.Envelope{FactID: "tomb", FactKind: kind, IsTombstone: true, Payload: map[string]any{"repository_id": "r"}}
	other := facts.Envelope{FactID: "other", FactKind: "file", Payload: map[string]any{"repository_id": "r"}}

	rows := SecurityAlertReconciliationKeyRows([]facts.Envelope{env, nonJSONAndScalars, tomb, other})
	if len(rows) != 8 {
		t.Fatalf("rows len = %d, want 8: %+v", len(rows), rows)
	}

	dbExec := &fakeKeyExecQueryer{}
	batch := make([]facts.Envelope, 0, 126)
	for i := 0; i < 126; i++ {
		e := env
		e.FactID = fmt.Sprintf("sa-b-%d", i)
		batch = append(batch, e)
	}
	if err := RefreshSecurityAlertReconciliationKeys(ctx, dbExec, batch); err != nil {
		t.Fatalf("Refresh batch error = %v", err)
	}
	if len(dbExec.calls) != 3 {
		t.Fatalf("exec calls = %d, want 3", len(dbExec.calls))
	}
	if err := RefreshSecurityAlertReconciliationKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{other}); err != nil {
		t.Fatalf("no-op refresh error = %v", err)
	}

	delErr := errors.New("del fail")
	if err := RefreshSecurityAlertReconciliationKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{0: delErr}}, batch[:1]); !errors.Is(err, delErr) {
		t.Fatalf("delete error = %v, want wrapped %v", err, delErr)
	}
	insErr := errors.New("ins fail")
	if err := RefreshSecurityAlertReconciliationKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{1: insErr}}, batch[:1]); !errors.Is(err, insErr) {
		t.Fatalf("insert error = %v, want wrapped %v", err, insErr)
	}

	convDB := &fakeKeyExecQueryer{
		queryResponses: []db.Rows{&fakeBoolRows{values: []bool{true}}, &fakeBoolRows{values: []bool{false}}},
	}
	conv, err := CheckRetiredKeyBackfillConvergence(ctx, convDB)
	if err != nil {
		t.Fatalf("CheckRetiredKeyBackfillConvergence() error = %v", err)
	}
	if !conv.AlertReconciliationUnconverged || conv.RelationshipReferenceUnconverged {
		t.Fatalf("convergence = %+v, want {true, false}", conv)
	}
	qErr := errors.New("query fail")
	if _, err := CheckRetiredKeyBackfillConvergence(ctx, &fakeKeyExecQueryer{queryErr: qErr}); !errors.Is(err, qErr) {
		t.Fatalf("first probe error = %v, want wrapped %v", err, qErr)
	}
	if _, err := CheckRetiredKeyBackfillConvergence(ctx, &fakeKeyExecQueryer{
		queryResponses: []db.Rows{&fakeBoolRows{values: []bool{false}}, &fakeBoolRows{values: []bool{true}, scanErr: qErr}},
	}); !errors.Is(err, qErr) {
		t.Fatalf("second probe scan error = %v, want wrapped %v", err, qErr)
	}
	if _, err := scanSingleBoolQuery(ctx, &fakeKeyExecQueryer{queryResponses: []db.Rows{&fakeBoolRows{rowsErr: qErr}}}, "SELECT 1"); !errors.Is(err, qErr) {
		t.Fatalf("rows.Err = %v, want wrapped %v", err, qErr)
	}
}
