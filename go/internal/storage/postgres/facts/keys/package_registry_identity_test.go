// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

func TestPackageRegistryIdentityKeysRowsAndRefresh(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if err := RefreshPackageRegistryIdentityKeys(ctx, nil, nil); err != nil {
		t.Fatalf("nil db error = %v", err)
	}
	if err := RefreshPackageRegistryIdentityKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{{FactID: " "}}); err != nil {
		t.Fatalf("blank fact IDs error = %v", err)
	}
	if err := insertPackageRegistryIdentityKeyBatch(ctx, &fakeKeyExecQueryer{}, nil); err != nil {
		t.Fatalf("empty batch error = %v", err)
	}

	makeEnv := func(id string) facts.Envelope {
		return facts.Envelope{
			FactID:       id,
			ScopeID:      "scope-reg",
			GenerationID: "gen-reg",
			FactKind:     chain.PackageRegistryPackageFactKind,
			Payload: map[string]any{
				"package_id":      "npm/lodash",
				"ecosystem":       "npm",
				"raw_name":        "lodash",
				"normalized_name": "lodash",
			},
		}
	}
	skipped := []facts.Envelope{
		{FactID: "t1", FactKind: chain.PackageRegistryPackageFactKind, IsTombstone: true, Payload: map[string]any{"package_id": "x"}},
		{FactID: "t2", FactKind: "file", Payload: map[string]any{"package_id": "x"}},
		{FactID: "t3", FactKind: chain.PackageRegistryPackageFactKind, Payload: map[string]any{"ecosystem": "npm"}},
	}
	if rows := PackageRegistryIdentityKeyRows(skipped); len(rows) != 0 {
		t.Fatalf("skipped envelopes produced %d rows, want 0", len(rows))
	}

	batch := make([]facts.Envelope, 0, packageRegistryIdentityKeyBatchSize+2)
	for i := 0; i < packageRegistryIdentityKeyBatchSize+2; i++ {
		batch = append(batch, makeEnv(fmt.Sprintf("reg-%d", i)))
	}
	dbExec := &fakeKeyExecQueryer{}
	if err := RefreshPackageRegistryIdentityKeys(ctx, dbExec, batch); err != nil {
		t.Fatalf("RefreshPackageRegistryIdentityKeys() error = %v", err)
	}
	if len(dbExec.calls) != 3 {
		t.Fatalf("exec calls = %d, want 3 (1 delete + 2 batches)", len(dbExec.calls))
	}

	delErr := errors.New("del fail")
	if err := RefreshPackageRegistryIdentityKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{0: delErr}}, batch[:1]); !errors.Is(err, delErr) {
		t.Fatalf("delete error = %v, want wrapped %v", err, delErr)
	}
	insErr := errors.New("ins fail")
	if err := RefreshPackageRegistryIdentityKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{1: insErr}}, batch[:1]); !errors.Is(err, insErr) {
		t.Fatalf("insert error = %v, want wrapped %v", err, insErr)
	}
}
