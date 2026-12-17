// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Offline unit tests for the indexes phase: catalog loading proves every
// row class (primary skip, unique failure, invalid skip, unrouted failure),
// the planner pins parent-attached and leaf-local builds, and the unit
// proves one build per call plus the FK/ANALYZE finish path.

func backfillLiveIndexRow(name, definition, reloptions string, primary, unique, valid, ready bool) []any {
	return []any{name, definition, reloptions, primary, unique, valid, ready}
}

const backfillGoodLeafDef = `CREATE INDEX fact_records_file_key_idx ON s.fact_records USING btree (scope_id, fact_id) WHERE ((fact_kind = 'file'::text) AND (is_tombstone = false))`

const backfillGlobalDef = `CREATE INDEX fact_records_scope_generation_idx ON s.fact_records USING btree (scope_id, generation_id)`

func backfillIndexUnitRunner(fake *fakeBackfillDB) *partitionBackfillRunner {
	route, err := routePartitionShadowIndex("fact_records_file_key_idx", backfillGoodLeafDef)
	if err != nil {
		panic("backfill test fixture routes the leaf index: " + err.Error())
	}
	indexes := []partitionShadowLiveIndex{{name: "fact_records_file_key_idx", definition: backfillGoodLeafDef, route: route}}
	return &partitionBackfillRunner{beginner: fake, database: fake, target: backfillStageTarget(), config: Config{}.withDefaults(), indexes: indexes, loaded: true}
}

func TestLoadPartitionLiveIndexesUnit(t *testing.T) {
	t.Parallel()

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryErrStep("pg_index", errFakeBackfillIO)}}
		if _, err := loadPartitionLiveIndexes(context.Background(), fake, backfillStageTarget()); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("loadPartitionLiveIndexes = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_index", &fakeBackfillRows{data: [][]any{{"x"}}, scanErr: errFakeBackfillIO}),
		}}
		if _, err := loadPartitionLiveIndexes(context.Background(), fake, backfillStageTarget()); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("loadPartitionLiveIndexes = %v, want an error wrapping the scan failure", err)
		}
	})

	t.Run("iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_index", &fakeBackfillRows{data: [][]any{backfillLiveIndexRow("a", backfillGoodLeafDef, "", false, false, true, true)}, queryErr: errFakeBackfillIO}),
		}}
		if _, err := loadPartitionLiveIndexes(context.Background(), fake, backfillStageTarget()); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("loadPartitionLiveIndexes = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("unique index fails closed", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_index", &fakeBackfillRows{data: [][]any{backfillLiveIndexRow("u", backfillGoodLeafDef, "", false, true, true, true)}}),
		}}
		_, err := loadPartitionLiveIndexes(context.Background(), fake, backfillStageTarget())
		if err == nil || !strings.Contains(err.Error(), "is unique") {
			t.Fatalf("loadPartitionLiveIndexes = %v, want the unique-index failure", err)
		}
	})

	t.Run("unrouted index fails closed", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_index", &fakeBackfillRows{data: [][]any{backfillLiveIndexRow("mystery", "CREATE INDEX mystery ON t USING btree (scope_id)", "", false, false, true, true)}}),
		}}
		_, err := loadPartitionLiveIndexes(context.Background(), fake, backfillStageTarget())
		if err == nil || !strings.Contains(err.Error(), "not a known global") {
			t.Fatalf("loadPartitionLiveIndexes = %v, want the unrouted-index failure", err)
		}
	})

	t.Run("primary invalid and unready rows never reach the router", func(t *testing.T) {
		t.Parallel()
		// The skipped rows carry definitions the router would reject, so a
		// skip-logic mutant surfaces as a routing error here.
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_index", &fakeBackfillRows{data: [][]any{
				backfillLiveIndexRow("fact_records_pkey", "CREATE UNIQUE INDEX fact_records_pkey ON t USING btree (fact_id)", "", true, true, true, true),
				backfillLiveIndexRow("broken", "CREATE INDEX broken ON t USING btree (scope_id)", "", false, false, false, true),
				backfillLiveIndexRow("stale", "CREATE INDEX stale ON t USING btree (scope_id)", "", false, false, true, false),
				backfillLiveIndexRow("leaf", backfillGoodLeafDef, "fastupdate=off", false, false, true, true),
			}}),
		}}
		indexes, err := loadPartitionLiveIndexes(context.Background(), fake, backfillStageTarget())
		if err != nil {
			t.Fatalf("loadPartitionLiveIndexes = (%v, %v), want no error", indexes, err)
		}
		if len(indexes) != 1 || indexes[0].name != "leaf" {
			t.Fatalf("loadPartitionLiveIndexes = %+v, want only the live secondary index", indexes)
		}
		if indexes[0].reloptions != "fastupdate=off" {
			t.Fatalf("loadPartitionLiveIndexes reloptions = %q, want the catalog value", indexes[0].reloptions)
		}
		if len(indexes[0].route.families) != 1 || indexes[0].route.families[0] != "code" {
			t.Fatalf("loadPartitionLiveIndexes route = %+v, want the code leaf", indexes[0].route)
		}
	})
}

func TestNextPartitionBuildUnit(t *testing.T) {
	t.Parallel()

	builds := []partitionIndexBuild{{name: "a", target: "t", definition: "d"}, {name: "b", target: "t", definition: "d"}}
	newTx := func(steps []fakeBackfillStep) *fakeBackfillDB { return &fakeBackfillDB{steps: steps} }

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		if _, err := nextPartitionBuild(context.Background(), newTx([]fakeBackfillStep{backfillQueryErrStep("relkind", errFakeBackfillIO)}), backfillStageTarget(), builds); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("nextPartitionBuild = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		tx := newTx([]fakeBackfillStep{backfillQueryStep("relkind", &fakeBackfillRows{data: [][]any{{"a"}}, scanErr: errFakeBackfillIO})})
		if _, err := nextPartitionBuild(context.Background(), tx, backfillStageTarget(), builds); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("nextPartitionBuild = %v, want an error wrapping the scan failure", err)
		}
	})

	t.Run("iteration error wraps", func(t *testing.T) {
		t.Parallel()
		tx := newTx([]fakeBackfillStep{backfillQueryStep("relkind", &fakeBackfillRows{data: [][]any{{"a"}}, queryErr: errFakeBackfillIO})})
		if _, err := nextPartitionBuild(context.Background(), tx, backfillStageTarget(), builds); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("nextPartitionBuild = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("first missing build wins", func(t *testing.T) {
		t.Parallel()
		tx := newTx([]fakeBackfillStep{backfillQueryStep("relkind", &fakeBackfillRows{data: [][]any{{"a"}}})})
		next, err := nextPartitionBuild(context.Background(), tx, backfillStageTarget(), builds)
		if err != nil {
			t.Fatalf("nextPartitionBuild = (%v, %v), want no error", next, err)
		}
		if next == nil || next.name != "b" {
			t.Fatalf("nextPartitionBuild = %+v, want build b", next)
		}
	})

	t.Run("no missing build returns nil", func(t *testing.T) {
		t.Parallel()
		tx := newTx([]fakeBackfillStep{backfillQueryStep("relkind", &fakeBackfillRows{data: [][]any{{"a"}, {"b"}}})})
		next, err := nextPartitionBuild(context.Background(), tx, backfillStageTarget(), builds)
		if err != nil {
			t.Fatalf("nextPartitionBuild = (%v, %v), want no error", next, err)
		}
		if next != nil {
			t.Fatalf("nextPartitionBuild = %+v, want nil when everything exists", next)
		}
	})
}

func TestPlanPartitionIndexBuildsUnit(t *testing.T) {
	t.Parallel()
	target := backfillStageTarget()

	t.Run("parent-attached build keeps the canonical name", func(t *testing.T) {
		t.Parallel()
		indexes := []partitionShadowLiveIndex{{name: "fact_records_scope_generation_idx", definition: backfillGlobalDef, route: partitionIndexRoute{parentAttached: true}}}
		builds, err := planPartitionIndexBuilds(target, indexes)
		if err != nil {
			t.Fatalf("planPartitionIndexBuilds = (%v, %v), want no error", builds, err)
		}
		if len(builds) != 1 || builds[0].name != "fact_records_scope_generation_idx" {
			t.Fatalf("planPartitionIndexBuilds = %+v, want the canonical parent build", builds)
		}
		if builds[0].target != target.qualifiedParent() {
			t.Fatalf("planPartitionIndexBuilds target = %q, want the shadow parent", builds[0].target)
		}
	})

	t.Run("single-family build stays on the leaf", func(t *testing.T) {
		t.Parallel()
		indexes := []partitionShadowLiveIndex{{name: "fact_records_file_key_idx", definition: backfillGoodLeafDef, route: partitionIndexRoute{families: []string{"code"}}}}
		builds, err := planPartitionIndexBuilds(target, indexes)
		if err != nil {
			t.Fatalf("planPartitionIndexBuilds = (%v, %v), want no error", builds, err)
		}
		if len(builds) != 1 || builds[0].name != "fact_records_file_key_idx" {
			t.Fatalf("planPartitionIndexBuilds = %+v, want the canonical leaf build", builds)
		}
		if builds[0].target != target.qualifiedLeaf("code") {
			t.Fatalf("planPartitionIndexBuilds target = %q, want the code leaf", builds[0].target)
		}
	})

	t.Run("multi-family build fans out per leaf", func(t *testing.T) {
		t.Parallel()
		indexes := []partitionShadowLiveIndex{{name: "fact_records_anchor_payload_trgm_idx", definition: backfillGoodLeafDef, route: partitionIndexRoute{families: []string{"cloud_infra", "code"}}}}
		builds, err := planPartitionIndexBuilds(target, indexes)
		if err != nil {
			t.Fatalf("planPartitionIndexBuilds = (%v, %v), want no error", builds, err)
		}
		if len(builds) != 2 || builds[0].name != "fact_records_anchor_payload_trgm_idx_cloud_infra" || builds[1].name != "fact_records_anchor_payload_trgm_idx_code" {
			t.Fatalf("planPartitionIndexBuilds = %+v, want one suffixed build per family", builds)
		}
	})

	t.Run("unrenderable definition fails closed", func(t *testing.T) {
		t.Parallel()
		indexes := []partitionShadowLiveIndex{{name: "fact_records_scope_generation_idx", definition: "junk", route: partitionIndexRoute{parentAttached: true}}}
		_, err := planPartitionIndexBuilds(target, indexes)
		if err == nil || !strings.Contains(err.Error(), "plan shadow index") {
			t.Fatalf("planPartitionIndexBuilds = %v, want the render failure", err)
		}
	})
}

func TestExecutePartitionIndexBuildUnit(t *testing.T) {
	t.Parallel()

	t.Run("statement_timeout clear error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillExecErrStep("SET LOCAL statement_timeout = 0", errFakeBackfillIO)}}
		build := partitionIndexBuild{name: "idx", target: "t", definition: "CREATE INDEX IF NOT EXISTS x ON t USING btree (a)"}
		if err := executePartitionIndexBuild(context.Background(), fake, build); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("executePartitionIndexBuild = %v, want an error wrapping the timeout clear failure", err)
		}
	})

	t.Run("build error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillExecStep("SET LOCAL statement_timeout = 0", 0),
			backfillExecErrStep("CREATE INDEX IF NOT EXISTS", errFakeBackfillIO),
		}}
		build := partitionIndexBuild{name: "idx", target: "t", definition: "CREATE INDEX IF NOT EXISTS x ON t USING btree (a)"}
		if err := executePartitionIndexBuild(context.Background(), fake, build); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("executePartitionIndexBuild = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("build executes the planned definition", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillExecStep("SET LOCAL statement_timeout = 0", 0),
			backfillExecStep("CREATE INDEX IF NOT EXISTS", 0),
		}}
		build := partitionIndexBuild{name: "idx", target: "t", definition: "CREATE INDEX IF NOT EXISTS x ON t USING btree (a)"}
		if err := executePartitionIndexBuild(context.Background(), fake, build); err != nil {
			t.Fatalf("executePartitionIndexBuild = %v, want nil", err)
		}
	})
}

func TestPartitionShadowFKsUnit(t *testing.T) {
	t.Parallel()

	fks := partitionShadowFKs(backfillStageTarget())
	if len(fks) != 2 {
		t.Fatalf("partitionShadowFKs = %+v, want both outbound keys", fks)
	}
	if fks[0].name != "fact_records_scope_id_fkey" || fks[0].column != "scope_id" || fks[0].reference != `"public"."ingestion_scopes" ("scope_id")` {
		t.Fatalf("partitionShadowFKs[0] = %+v, want the scope key", fks[0])
	}
	if fks[1].name != "fact_records_generation_id_fkey" || fks[1].column != "generation_id" || fks[1].reference != `"public"."scope_generations" ("generation_id")` {
		t.Fatalf("partitionShadowFKs[1] = %+v, want the generation key", fks[1])
	}
}

func TestRunIndexUnit(t *testing.T) {
	t.Parallel()

	seed := backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1)
	lockIndexes := func() fakeBackfillStep {
		return backfillQueryStep("FOR UPDATE", backfillLockRows("indexes", "", 0, 0, 0))
	}
	emptyNames := func() fakeBackfillStep {
		return backfillQueryStep("relkind", &fakeBackfillRows{})
	}

	for _, tc := range []struct {
		name        string
		preloaded   bool
		steps       []fakeBackfillStep
		wantDone    bool
		wantPhase   string
		wantIndexes int
		wantErrIs   error
		wantText    string
	}{
		{
			name:      "catalog load error wraps",
			steps:     []fakeBackfillStep{backfillQueryErrStep("pg_index", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "unrouted catalog index fails the plan",
			steps: []fakeBackfillStep{
				backfillQueryStep("pg_index", &fakeBackfillRows{data: [][]any{backfillLiveIndexRow("mystery", "CREATE INDEX mystery ON t USING btree (scope_id)", "", false, false, true, true)}}),
			},
			wantText: "not a known global",
		},
		{
			name:      "begin error wraps",
			preloaded: true,
			steps:     []fakeBackfillStep{backfillBeginErrStep(errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "seed error wraps",
			preloaded: true,
			steps:     []fakeBackfillStep{backfillExecErrStep("INSERT INTO fact_records_partition_backfill_progress", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "foreign phase returns its phase untouched",
			preloaded: true,
			steps: []fakeBackfillStep{
				seed,
				backfillQueryStep("FOR UPDATE", backfillLockRows("copy", "", 0, 0, 0)),
			},
			wantPhase: factRecordsPartitionPhaseCopy,
		},
		{
			name:      "existing-index probe error wraps",
			preloaded: true,
			steps: []fakeBackfillStep{
				seed, lockIndexes(),
				backfillQueryErrStep("relkind", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "index build error wraps",
			preloaded: true,
			steps: []fakeBackfillStep{
				seed, lockIndexes(), emptyNames(),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecErrStep("CREATE INDEX IF NOT EXISTS", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "progress update error wraps",
			preloaded: true,
			steps: []fakeBackfillStep{
				seed, lockIndexes(), emptyNames(),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecStep("CREATE INDEX IF NOT EXISTS", 0),
				backfillExecErrStep("indexes_built", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "build commit error wraps",
			preloaded: true,
			steps: []fakeBackfillStep{
				seed, lockIndexes(), emptyNames(),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecStep("CREATE INDEX IF NOT EXISTS", 0),
				backfillExecStep("indexes_built", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "one build commits per unit",
			preloaded: true,
			steps: []fakeBackfillStep{
				seed, lockIndexes(), emptyNames(),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecStep("CREATE INDEX IF NOT EXISTS", 0),
				backfillExecStep("indexes_built", 1),
			},
			wantPhase:   factRecordsPartitionPhaseIndexes,
			wantIndexes: 1,
		},
		{
			name:      "finished builds take the analyze and advance path",
			preloaded: true,
			steps: []fakeBackfillStep{
				seed, lockIndexes(),
				backfillQueryStep("relkind", fakeBackfillRow("fact_records_file_key_idx")),
				backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
				backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecStep("ANALYZE", 0),
				backfillExecStep("SET phase", 1),
			},
			wantPhase: factRecordsPartitionPhaseDeltaDrain,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			runner := backfillIndexUnitRunner(fake)
			runner.loaded = tc.preloaded
			report := &Report{}
			done, phase, err := runner.runIndexUnit(context.Background(), report)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("runIndexUnit = (%v, %q, %v), want an error wrapping the failure", done, phase, err)
				}
				if done {
					t.Fatalf("runIndexUnit done = true on error, want false")
				}
				return
			}
			if tc.wantText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantText) {
					t.Fatalf("runIndexUnit = (%v, %q, %v), want an error containing %q", done, phase, err, tc.wantText)
				}
				return
			}
			if err != nil {
				t.Fatalf("runIndexUnit = (%v, %q, %v), want no error", done, phase, err)
			}
			if done != tc.wantDone || phase != tc.wantPhase {
				t.Fatalf("runIndexUnit = (%v, %q, %v), want (%v, %q)", done, phase, err, tc.wantDone, tc.wantPhase)
			}
			if report.IndexesBuilt != tc.wantIndexes {
				t.Fatalf("runIndexUnit report = %+v, want %d built indexes", report, tc.wantIndexes)
			}
		})
	}
}
