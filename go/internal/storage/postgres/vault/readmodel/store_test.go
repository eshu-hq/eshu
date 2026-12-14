// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

var t0 = time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)

func entry(kind readmodel.EntityKind, key, gen string, token int64) readmodel.Entry {
	return readmodel.Entry{
		Fence:          fenced.Fence{GenerationID: gen, Token: token, ObservedAt: t0},
		Key:            readmodel.Key{EntityKind: kind, EntityKey: key},
		VaultClusterID: "cluster-a",
		Namespace:      "root",
	}
}

func TestReplaceRejectsInvalidWritesBeforeTouchingTheDatabase(t *testing.T) {
	t.Parallel()
	zero := fenced.Fence{Token: 1}
	cases := map[string]readmodel.Write{
		"missing scope":   {GenerationID: "g"},
		"unknown kind":    {ScopeID: "s", GenerationID: "g", Entries: []readmodel.Entry{entry("kv_secret", "k", "", 1)}},
		"blank key":       {ScopeID: "s", GenerationID: "g", Entries: []readmodel.Entry{entry(readmodel.KindAuthMount, " ", "", 1)}},
		"zero snapshot":   {ScopeID: "s", GenerationID: "g", Snapshot: &zero},
		"bad deletion":    {ScopeID: "s", GenerationID: "g", Deletions: []readmodel.Deletion{{Fence: fenced.Fence{Token: 1, ObservedAt: t0}, Key: readmodel.Key{EntityKind: readmodel.KindAuthRole}}}},
		"zero observedAt": {ScopeID: "s", GenerationID: "g", Entries: []readmodel.Entry{{Key: readmodel.Key{EntityKind: readmodel.KindAuthRole, EntityKey: "r"}}}},
	}
	for name, write := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := &fake.DB{}
			if _, err := readmodel.NewStore(database).Replace(context.Background(), write); err == nil {
				t.Fatal("Replace accepted an invalid write")
			}
			if len(database.Statements) != 0 {
				t.Fatalf("invalid write touched the database: %d statements", len(database.Statements))
			}
		})
	}
}

func TestReplaceCompleteSnapshotPrunesUnderFence(t *testing.T) {
	t.Parallel()
	database := &fake.DB{Affected: map[string]int64{"NOT EXISTS": 2}}
	snapshot := fenced.Fence{Token: 7, ObservedAt: t0}
	res, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{
		ScopeID: "vault:cluster-a", GenerationID: "gen-2",
		Entries: []readmodel.Entry{
			entry(readmodel.KindAuthRole, "role-b", "", 2),
			entry(readmodel.KindAuthMount, "mount-a", "gen-1", 5),
		},
		Snapshot: &snapshot,
	})
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if res.Upserted != 2 || res.Pruned != 2 {
		t.Fatalf("result = %+v", res)
	}
	upsert := database.Executed("INSERT INTO vault_inventory_current")[0]
	if gens := upsert.Args[3].(array.StringArray); strings.Join(gens, ",") != "gen-1,gen-2" {
		t.Fatalf("generations = %v, want each row's own generation", gens)
	}
	prunes := database.Executed("NOT EXISTS")
	if len(prunes) != 1 {
		t.Fatalf("prune statements = %d, want 1", len(prunes))
	}
	args := prunes[0].Args
	if args[0] != "vault:cluster-a" || args[1] != "gen-2" || args[2] != "7" {
		t.Fatalf("prune fence args = %v", args[:4])
	}
	if kinds := args[4].(array.StringArray); strings.Join(kinds, ",") != "auth_mount,auth_role" {
		t.Fatalf("keep kinds = %v", kinds)
	}
	if strings.Contains(prunes[0].Query, ">= t.observed_at") {
		t.Fatal("prune admits an equal fence; it must strictly outrank")
	}
}

func TestReplacePartialGenerationNeverPrunes(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	if _, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{
		ScopeID: "s", GenerationID: "g", Entries: []readmodel.Entry{entry(readmodel.KindACLPolicy, "p", "", 1)},
	}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if n := len(database.Executed("NOT EXISTS")); n != 0 {
		t.Fatalf("partial generation pruned: %d statements", n)
	}
}

func TestReplaceSupersededWritesNothing(t *testing.T) {
	t.Parallel()
	database := &fake.DB{ActiveGeneration: "gen-new"}
	snapshot := fenced.Fence{Token: 1, ObservedAt: t0}
	res, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{
		ScopeID: "s", GenerationID: "gen-old", Snapshot: &snapshot,
		Entries: []readmodel.Entry{entry(readmodel.KindKVMetadata, "m|f", "", 1)},
	})
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if !res.Superseded || res.StaleSkipped != 1 {
		t.Fatalf("result = %+v", res)
	}
	if len(database.Executed("INSERT INTO")) != 0 || len(database.Executed("DELETE")) != 0 {
		t.Fatal("superseded write mutated rows")
	}
}

func TestReplaceEncodesRulesAndMetadata(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	e := entry(readmodel.KindACLPolicy, "policy-1", "", 1)
	e.PolicyName = "app-read"
	e.Rules = []readmodel.Rule{{Path: "secret/data/app/*", Capabilities: []string{"read", "list"}, DeniedParametersPresent: true}}
	e.RuleCount = 1
	e.Capabilities = []string{"list", "read"}
	local := true
	e.Metadata = readmodel.Metadata{MountJoinKey: "mount-1", Local: &local}
	if _, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{ScopeID: "s", GenerationID: "g", Entries: []readmodel.Entry{e}}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	args := database.Executed("INSERT INTO vault_inventory_current")[0].Args
	cell := func(i int) string { return args[i].(array.StringArray)[0] }
	if cell(23) != `[{"path":"secret/data/app/*","capabilities":["read","list"],"denied_parameters_present":true}]` {
		t.Fatalf("rules = %s", cell(23))
	}
	if cell(24) != "1" || cell(25) != `{"mount_join_key":"mount-1","local":true}` || cell(17) != `["list","read"]` {
		t.Fatalf("rule_count=%s metadata=%s capabilities=%s", cell(24), cell(25), cell(17))
	}
}
