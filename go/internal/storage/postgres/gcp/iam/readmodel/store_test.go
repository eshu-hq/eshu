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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
)

var t0 = time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)

const resource = "//storage.googleapis.com/projects/_/buckets/demo"

func binding(role, gen string, token int64) readmodel.Binding {
	return readmodel.Binding{
		Fence:            fenced.Fence{GenerationID: gen, Token: token, ObservedAt: t0},
		BindingKey:       readmodel.KeyFor(resource, "storage.googleapis.com/Bucket", role, ""),
		FullResourceName: resource,
		AssetType:        "storage.googleapis.com/Bucket",
		Role:             role,
		Members:          []readmodel.Member{{MemberClass: "service_account", MemberFingerprint: "fp:1"}},
	}
}

func TestKeyForSeparatesConditionAndRole(t *testing.T) {
	t.Parallel()
	base := readmodel.KeyFor(resource, "a", "roles/viewer", "")
	if base == "" {
		t.Fatal("KeyFor returned an empty key")
	}
	if base != readmodel.KeyFor(resource, "a", "roles/viewer", "") {
		t.Fatal("KeyFor is not deterministic")
	}
	for name, other := range map[string]string{
		"role":      readmodel.KeyFor(resource, "a", "roles/editor", ""),
		"condition": readmodel.KeyFor(resource, "a", "roles/viewer", "fp:cond"),
		"asset":     readmodel.KeyFor(resource, "b", "roles/viewer", ""),
		"boundary":  readmodel.KeyFor(resource+"a", "", "roles/viewer", ""),
	} {
		if other == base {
			t.Fatalf("%s change kept the same binding key", name)
		}
	}
}

func TestPersonalPrincipal(t *testing.T) {
	t.Parallel()
	for principal, want := range map[string]bool{
		"user:alice@example.com":                      true,
		"USER:alice@example.com":                      true,
		" group:ops@example.com":                      true,
		"deleted:user:bob@example.com?uid=1":          true,
		"deleted:group:old@example.com?uid=2":         true,
		"serviceAccount:svc@demo.iam.gserviceaccount": false,
		"principalSet://iam.googleapis.com/pool":      false,
		"allUsers":                                    false,
		"projectOwner:demo":                           false,
		"domain:example.com":                          false,
		"deleted:serviceAccount:svc@demo?uid=3":       false,
	} {
		if got := readmodel.PersonalPrincipal(principal); got != want {
			t.Fatalf("PersonalPrincipal(%q) = %t, want %t", principal, got, want)
		}
	}
}

func TestReplaceRejectsInvalidWritesBeforeTouchingTheDatabase(t *testing.T) {
	t.Parallel()
	zero := fenced.Fence{Token: 1}
	personal := binding("roles/viewer", "", 1)
	personal.MemberPrincipals = []string{"user:alice@example.com"}
	noKey := binding("roles/viewer", "", 1)
	noKey.BindingKey = " "
	noRole := binding(" ", "", 1)
	noMembers := binding("roles/viewer", "", 1)
	noMembers.Members = nil
	unfenced := binding("roles/viewer", "", 1)
	unfenced.ObservedAt = time.Time{}
	cases := map[string]readmodel.Write{
		"missing scope":      {GenerationID: "g"},
		"missing generation": {ScopeID: "s"},
		"blank key":          {ScopeID: "s", GenerationID: "g", Bindings: []readmodel.Binding{noKey}},
		"blank role":         {ScopeID: "s", GenerationID: "g", Bindings: []readmodel.Binding{noRole}},
		"no members":         {ScopeID: "s", GenerationID: "g", Bindings: []readmodel.Binding{noMembers}},
		"personal principal": {ScopeID: "s", GenerationID: "g", Bindings: []readmodel.Binding{personal}},
		"zero observedAt":    {ScopeID: "s", GenerationID: "g", Bindings: []readmodel.Binding{unfenced}},
		"zero snapshot":      {ScopeID: "s", GenerationID: "g", Snapshot: &zero},
		"blank deletion":     {ScopeID: "s", GenerationID: "g", Deletions: []readmodel.Deletion{{Fence: fenced.Fence{Token: 1, ObservedAt: t0}}}},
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

func TestReplaceCompleteSnapshotUpsertsAndPrunesUnderFence(t *testing.T) {
	t.Parallel()
	database := &fake.DB{Affected: map[string]int64{"NOT EXISTS": 3}}
	snapshot := fenced.Fence{Token: 9, ObservedAt: t0}
	viewer := binding("roles/viewer", "", 2)
	viewer.MemberPrincipals = []string{"serviceAccount:b@x", "allUsers", "serviceAccount:b@x"}
	res, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{
		ScopeID: "gcp:project:demo:iam_policy", GenerationID: "gen-2",
		Bindings: []readmodel.Binding{viewer, binding("roles/editor", "gen-1", 5)},
		Snapshot: &snapshot,
	})
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if res.Upserted != 2 || res.Pruned != 3 || res.Superseded {
		t.Fatalf("result = %+v", res)
	}
	upserts := database.Executed("INSERT INTO gcp_iam_bindings_current")
	if len(upserts) != 1 {
		t.Fatalf("upsert statements = %d, want 1", len(upserts))
	}
	args := upserts[0].Args
	if gens := args[2].(array.StringArray); strings.Join(gens, ",") != "gen-1,gen-2" && strings.Join(gens, ",") != "gen-2,gen-1" {
		t.Fatalf("generations = %v, want each row's own generation", gens)
	}
	principals := strings.Join(args[13].(array.StringArray), "|")
	if !strings.Contains(principals, `["allUsers","serviceAccount:b@x"]`) {
		t.Fatalf("member_principals cells = %s, want sorted distinct", principals)
	}
	if !strings.Contains(principals, `[]`) {
		t.Fatalf("member_principals cells = %s, want '[]' for a binding without principals", principals)
	}
	prunes := database.Executed("NOT EXISTS")
	if len(prunes) != 1 {
		t.Fatalf("prune statements = %d, want 1", len(prunes))
	}
	if p := prunes[0].Args; p[0] != "gcp:project:demo:iam_policy" || p[1] != "gen-2" || p[2] != "9" {
		t.Fatalf("prune fence args = %v", p[:4])
	}
	if strings.Contains(prunes[0].Query, ">= t.observed_at") {
		t.Fatal("prune admits an equal fence; it must strictly outrank")
	}
}

func TestReplaceKeepsWinningFenceForDuplicateKey(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	older := binding("roles/viewer", "", 1)
	older.FactID = "older"
	newer := binding("roles/viewer", "", 4)
	newer.FactID = "newer"
	if _, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{
		ScopeID: "s", GenerationID: "g", Bindings: []readmodel.Binding{newer, older},
	}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	args := database.Executed("INSERT INTO")[0].Args
	if facts := args[4].(array.StringArray); len(facts) != 1 || facts[0] != "newer" {
		t.Fatalf("fact ids = %v, want only the winning fence", facts)
	}
}

func TestReplacePartialGenerationNeverPrunes(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	res, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{
		ScopeID: "s", GenerationID: "g", Bindings: []readmodel.Binding{binding("roles/viewer", "", 1)},
		Deletions: []readmodel.Deletion{{Fence: fenced.Fence{Token: 1, ObservedAt: t0}, BindingKey: "gone"}},
	})
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if n := len(database.Executed("NOT EXISTS")); n != 0 {
		t.Fatalf("partial generation pruned: %d statements", n)
	}
	if n := len(database.Executed("DELETE FROM gcp_iam_bindings_current")); n != 1 {
		t.Fatalf("tombstone delete statements = %d, want 1", n)
	}
	if res.Deleted != 1 {
		t.Fatalf("result = %+v", res)
	}
}

func TestReplaceSupersededWritesNothing(t *testing.T) {
	t.Parallel()
	database := &fake.DB{ActiveGeneration: "gen-new"}
	snapshot := fenced.Fence{Token: 1, ObservedAt: t0}
	res, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{
		ScopeID: "s", GenerationID: "gen-old", Snapshot: &snapshot,
		Bindings: []readmodel.Binding{binding("roles/viewer", "", 1)},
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
