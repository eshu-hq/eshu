// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package db_test

import (
	"reflect"
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const coreReadContractsVersion = "v0"

var frozenReadStore = []string{
	"BeginReadOnlySnapshot func(context.Context) (db.ReadTransaction, error)",
	"QueryContext func(context.Context, string, ...interface {}) (db.Rows, error)",
	"QueryRowContext func(context.Context, string, ...interface {}) db.Row",
}

func TestReadStoreContractIsVersioned(t *testing.T) {
	t.Parallel()

	rt := reflect.TypeOf((*db.ReadStore)(nil)).Elem()
	var got []string
	for i := 0; i < rt.NumMethod(); i++ {
		m := rt.Method(i)
		got = append(got, m.Name+" "+m.Type.String())
	}
	sort.Strings(got)
	if len(got) != len(frozenReadStore) {
		t.Fatalf("ReadStore method set = %q (len %d), want frozen %q (len %d): bump %s with the read-port change", got, len(got), frozenReadStore, len(frozenReadStore), coreReadContractsVersion)
	}
	for i := range got {
		if got[i] != frozenReadStore[i] {
			t.Errorf("ReadStore method set differs at index %d: got %q, want %q: bump %s with the read-port change", i, got[i], frozenReadStore[i], coreReadContractsVersion)
		}
	}
}
