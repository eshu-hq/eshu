// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/ssmhost"
)

var ssmTestCapture = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func ssmTestPlan() (SeedPlan, []ssmHostAnchor) {
	plan := BuildSeedPlan(SeedPlanOptions{TotalScopes: 800})
	return plan, ssmHostAnchorsFromPlan(plan)
}

// TestBuildSSMHostFactsPlansTheRowsTheRouteReads pins the corpus shape (#11808):
// counts, kinds, spread over 100 anchor scopes, and a host count far above the
// page prefix, so the route reads real ranked rows and the limit truncates.
func TestBuildSSMHostFactsPlansTheRowsTheRouteReads(t *testing.T) {
	t.Parallel()
	plan, anchors := ssmTestPlan()
	if len(anchors) != 100 {
		t.Fatalf("anchors = %d, want 100 of 800 scopes", len(anchors))
	}
	planned := BuildSSMHostFacts(anchors, ssmHostDefaultCount, ssmTestCapture)

	kinds := map[string]int{}
	scopes := map[string]bool{}
	ids := map[string]bool{}
	for _, f := range planned {
		kinds[f.Kind]++
		scopes[f.ScopeID] = true
		if ids[f.FactID] {
			t.Fatalf("duplicate fact id %s", f.FactID)
		}
		ids[f.FactID] = true
	}
	stale := 0
	for _, a := range anchors {
		if len(a.SupersededIDs) > 0 {
			stale++
		}
	}
	if stale == 0 {
		t.Fatal("no anchor has a superseded generation; the stale control rows cannot exist")
	}
	wantPlatform := ssmHostDefaultCount + stale
	wantApp := ssmHostDefaultCount*ssmHostApplicationsPerHost + stale*ssmHostApplicationsPerHost
	if kinds[cloud.SSMHostPlatformFactKind] != wantPlatform || kinds[cloud.SSMHostApplicationFactKind] != wantApp {
		t.Fatalf("kinds = %v, want platform %d application %d", kinds, wantPlatform, wantApp)
	}
	if len(kinds) != 2 {
		t.Fatalf("unexpected fact kinds: %v", kinds)
	}
	if len(scopes) != len(anchors) {
		t.Fatalf("facts span %d scopes, want %d", len(scopes), len(anchors))
	}

	rows, hosts := SelectedSSMHostRows(plan, planned)
	if hosts != ssmHostDefaultCount {
		t.Fatalf("selected hosts = %d, want %d", hosts, ssmHostDefaultCount)
	}
	if want := ssmHostDefaultCount * (1 + ssmHostApplicationsPerHost); rows != want {
		t.Fatalf("selected rows = %d, want %d (stale-generation rows must not be selected)", rows, want)
	}
	if rows >= len(planned) {
		t.Fatalf("selected %d of %d rows: the stale-generation control rows were selected", rows, len(planned))
	}
	if hosts <= ssmHostPagePrefix {
		t.Fatalf("hosts %d do not exceed the page prefix %d: the limit would not bite", hosts, ssmHostPagePrefix)
	}
	if err := checkSSMHostCorpus(plan, planned); err != nil {
		t.Fatal(err)
	}
}

// TestBuildSSMHostFactsIsDeterministic pins that the same inputs plan the same
// rows, so two gate runs measure the same corpus.
func TestBuildSSMHostFactsIsDeterministic(t *testing.T) {
	t.Parallel()
	_, anchors := ssmTestPlan()
	a := BuildSSMHostFacts(anchors, 500, ssmTestCapture)
	b := BuildSSMHostFacts(anchors, 500, ssmTestCapture)
	if len(a) != len(b) {
		t.Fatalf("len %d != %d", len(a), len(b))
	}
	for i := range a {
		if a[i].FactID != b[i].FactID || a[i].StableKey != b[i].StableKey || a[i].GenerationID != b[i].GenerationID {
			t.Fatalf("row %d differs between runs", i)
		}
	}
}

// TestSSMHostFactsMatchTheReducerContract decodes every planned payload with
// the reducer's own strict decoders and recomputes each stable key: the corpus
// is the real payload shape, and the handler's host-tuple window fields
// (partition, account_id, region, instance_id) are present on every row.
func TestSSMHostFactsMatchTheReducerContract(t *testing.T) {
	t.Parallel()
	_, anchors := ssmTestPlan()
	for _, f := range BuildSSMHostFacts(anchors, 300, ssmTestCapture) {
		for _, key := range []string{"partition", "account_id", "region", "instance_id"} {
			if s, _ := f.Payload[key].(string); s == "" {
				t.Fatalf("fact %s lacks window field %s", f.FactID, key)
			}
		}
		env := ssmHostEnvelope(f)
		switch f.Kind {
		case cloud.SSMHostApplicationFactKind:
			app, err := ssmhost.DecodeApplication(env)
			if err != nil {
				t.Fatalf("fact %s: reducer decoder rejects the payload: %v", f.FactID, err)
			}
			if got := ssmhost.ApplicationStableKey(app); got != f.StableKey {
				t.Fatalf("fact %s stable key %q != reducer key %q", f.FactID, f.StableKey, got)
			}
		case cloud.SSMHostPlatformFactKind:
			platform, err := ssmhost.DecodePlatform(env)
			if err != nil {
				t.Fatalf("fact %s: reducer decoder rejects the payload: %v", f.FactID, err)
			}
			if got := ssmhost.PlatformStableKey(platform); got != f.StableKey {
				t.Fatalf("fact %s stable key %q != reducer key %q", f.FactID, f.StableKey, got)
			}
		default:
			t.Fatalf("unexpected kind %s", f.Kind)
		}
	}
}

// TestSSMHostHostsAreUniqueTuples pins that every seeded host is its own
// partition/account/region/instance tuple, so DENSE_RANK ranks the whole fleet.
func TestSSMHostHostsAreUniqueTuples(t *testing.T) {
	t.Parallel()
	plan, anchors := ssmTestPlan()
	planned := BuildSSMHostFacts(anchors, 1000, ssmTestCapture)
	if _, hosts := SelectedSSMHostRows(plan, planned); hosts != 1000 {
		t.Fatalf("distinct host tuples = %d, want 1000", hosts)
	}
}

// TestSSMHostCorpusGuardRefusesAShortOrEmptyFleet is the seeded violation: with
// the seed disabled (zero hosts) or sized under the page prefix, the corpus
// guard fails, and a corpus whose rows sit only on superseded generations
// selects nothing. The clean corpus passes.
func TestSSMHostCorpusGuardRefusesAShortOrEmptyFleet(t *testing.T) {
	t.Parallel()
	plan, anchors := ssmTestPlan()

	if err := checkSSMHostCorpus(plan, BuildSSMHostFacts(anchors, 0, ssmTestCapture)); err == nil {
		t.Fatal("disabled seed (0 hosts) passed the corpus guard")
	}
	if err := checkSSMHostCorpus(plan, BuildSSMHostFacts(anchors, ssmHostPagePrefix, ssmTestCapture)); err == nil {
		t.Fatal("a fleet no larger than the page prefix passed the corpus guard")
	}

	// Every fact moved to a superseded generation: the predicates select none.
	moved := BuildSSMHostFacts(anchors, 500, ssmTestCapture)
	for i := range moved {
		moved[i].GenerationID = moved[i].ScopeID + "-gen-0-superseded"
	}
	if err := checkSSMHostCorpus(plan, moved); err == nil {
		t.Fatal("facts on non-active generations passed the corpus guard")
	}

	if err := checkSSMHostCorpus(plan, BuildSSMHostFacts(anchors, ssmHostDefaultCount, ssmTestCapture)); err != nil {
		t.Fatalf("clean corpus failed the guard: %v", err)
	}
}

// TestSSMHostSeedKindsMatchTheHandlerSQL reads the handler's SQL source and
// pins that it filters on exactly the two kinds the seed writes: a rename in
// the handler would otherwise leave the corpus unread while the unit test
// still passed against the seed's own constants.
func TestSSMHostSeedKindsMatchTheHandlerSQL(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../internal/query/ssm_host_inventory_facts.go")
	if err != nil {
		t.Fatal(err)
	}
	want := "fact_records.fact_kind IN ('" + cloud.SSMHostApplicationFactKind + "', '" + cloud.SSMHostPlatformFactKind + "')"
	if !strings.Contains(string(src), want) {
		t.Fatalf("handler SQL no longer filters on %q; the seed would not be read", want)
	}
}

// TestSSMHostRowsShapeMatchesTheColumnList pins the COPY row width and the
// durable contract columns the seed sets.
func TestSSMHostRowsShapeMatchesTheColumnList(t *testing.T) {
	t.Parallel()
	_, anchors := ssmTestPlan()
	rows, err := ssmHostRows(BuildSSMHostFacts(anchors, 20, ssmTestCapture), ssmTestCapture)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for _, r := range rows {
		if len(r) != len(ssmHostFactColumns) {
			t.Fatalf("row width %d != %d columns", len(r), len(ssmHostFactColumns))
		}
		if r[5] != "1.0.0" || r[6] != "aws" || r[7] != "reported" {
			t.Fatalf("contract columns = %v %v %v, want 1.0.0 aws reported", r[5], r[6], r[7])
		}
	}
}
