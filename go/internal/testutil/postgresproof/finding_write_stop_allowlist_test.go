// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The shrink-only allowlist of every caller of the finding write stop's disarm forms
// (#10880 PR-C2 k, arbiter-c2-n-armed section 4). Proof databases start armed. A caller
// that disables the stop, scoped (SeedFindingFacts) or for a whole test
// (DisarmFindingWriteStopForTest), or through the raw primitives, is named here with a
// one-line reason, so a forgotten disarm cannot spread: an unlisted caller fails, and an
// entry whose file no longer calls any form fails too, so the list only shrinks.
//
// The reason says which of two classes the file is in: it plants frozen finding facts around
// code that runs armed (scoped), or it models a schema from before C2 and may run disarmed
// for the whole test.
var findingWriteStopCallers = map[string]string{
	"internal/storage/postgres/supply_chain_impact_fact_write_stop_live_test.go":                       "tests the stop itself: seeds one frozen row scoped, and disarms a whole subtest to prove a re-apply keeps a disabled trigger disabled",
	"internal/storage/postgres/supply_chain_impact_pre_c2_live_helpers_test.go":                        "openPreC2ReplaceSetLiveDB: whole-test disarm for the proofs that model a pre-C2 schema (old-writer fence, backfill, drain, verify, key fill, differentials against the frozen fact statements)",
	"internal/storage/postgres/supply_chain_impact_pre_c2_isolated_helpers_test.go":                    "openPreC2IsolatedLiveDB: the same whole-test disarm for the pre-C2 proofs that open an isolated schema (drain and reader equality against the frozen fact reads)",
	"internal/storage/postgres/supply_chain_impact_winners_isolated_schema_live_test.go":               "the isolated-schema capture proof plants one frozen finding fact in a scoped window (the supports sync, pointer move, and scope delete run armed)",
	"internal/storage/postgres/supply_chain_impact_advisory_group_winners_live_test.go":                "the advisory-group winners proof plants three frozen finding facts in a scoped window (the winners reads run armed)",
	"internal/storage/postgres/supply_chain_impact_capped_scope_live_test.go":                          "openCappedScopeLiveDB: the capped-scope proof plants one frozen finding fact in a scoped window (the handler pass runs armed)",
	"internal/storage/postgres/supply_chain_impact_fanout_live_test.go":                                "fanOutLiveDB: no disarm; the fan-out family plants each frozen finding fact in a scoped SeedFindingFacts window at its seed site (the holder reads under test run armed)",
	"internal/storage/postgres/supply_chain_impact_fanout_adaptive_split_live_test.go":                 "the adaptive-split and cap-probe fixtures plant frozen finding facts in scoped windows (the holder and probe reads run armed)",
	"internal/storage/postgres/supply_chain_impact_fanout_h3_diff_live_test.go":                        "the h3-diff fixture plants frozen finding facts in a scoped window (the holder reads run armed)",
	"internal/storage/postgres/supply_chain_impact_fanout_key_range_live_test.go":                      "the key-range seed plants frozen finding facts in a scoped window (the holder reads run armed)",
	"internal/storage/postgres/supply_chain_impact_fanout_key_range_token_diff_live_test.go":           "the token seed plants frozen finding facts in a scoped window (the holder reads run armed)",
	"internal/storage/postgres/supply_chain_impact_fanout_key_range_token_length_live_test.go":         "the token-length proofs plant frozen finding facts in scoped windows (the token reads run armed)",
	"internal/storage/postgres/supply_chain_impact_fanout_rekey_explain_live_test.go":                  "the rekey proof plants its frozen finding-fact bulk in a scoped window (the rekey reads run armed)",
	"internal/storage/postgres/supply_chain_impact_holder_family_oracle_live_test.go":                  "the family seed plants its frozen finding-fact corpus in a scoped window (the holder reads run armed)",
	"internal/storage/postgres/supply_chain_impact_holder_reads_supports_live_test.go":                 "the reads seed plants frozen finding facts in a scoped window (the holder reads run armed)",
	"internal/storage/postgres/supply_chain_impact_holder_supports_plan_live_test.go":                  "the plan corpus plants its frozen finding-fact bulk in a scoped window (the planner reads run armed)",
	"internal/storage/postgres/supply_chain_impact_manifest_trigger_live_test.go":                      "the manifest seed plants frozen finding facts in a scoped window (the manifest reads run armed)",
	"internal/storage/postgres/supply_chain_impact_out_of_stamp_linked_live_test.go":                   "the linked-row seed plants one frozen finding fact in a scoped window (the probe reads run armed)",
	"internal/storage/postgres/supply_chain_impact_scoped_packages_live_test.go":                       "the scoped-row seed plants one frozen finding fact in a scoped window (the seed read runs armed)",
	"internal/reducer/advisory/group/parity_live_test.go":                                              "the parity base plants one frozen finding fact in a scoped window (the parity reads run armed)",
	"internal/query/supply/chain/impact/findings_protected_target_live_test.go":                        "the skip-gated fixture plants frozen finding facts in a scoped window (hermetic-only until #9468 opens the gate)",
	"internal/query/supply/chain/impact/domain_family_pruning_live_test.go":                            "the partition-pruning parity proof plants frozen finding facts in a scoped SeedFindingFacts window (all EXPLAIN and EXCEPT ALL parity reads run armed)",
	"internal/storage/postgres/supply_chain_impact_fencing_live_test.go":                               "RetractsLegacyZeroRows plants one frozen legacy finding fact scoped (SeedFindingFacts); the pass under test runs armed",
	"internal/storage/postgres/supply_chain_impact_replace_set_live_test.go":                           "the boundary proof plants two frozen finding facts in a scoped window (the other-kind row rides along; the writer pass runs armed)",
	"internal/storage/postgres/supply_chain_impact_stable_key_fill_live_test.go":                       "fillSeedRowsPadded plants the frozen finding-fact bulk and fillShapeSeed clears the empty twin key in scoped windows (the supports sync, the fill, and the keyed probes run armed)",
	"internal/storage/postgres/supply_chain_impact_supports_backfill_live_test.go":                     "supportsBackfillSeed and the race-facts plant freeze the pre-C2 writer's finding facts in a scoped window, and supportsVerifyMaintainedWriterTwins applies the fact side of a writer pass between verify slices in one, then restores the opener's whole-test disarm (the backfill, the racing writers and the lock holder run armed; after a twin sync the verify slices and the next writer pass run disarmed)",
	"internal/storage/postgres/supply_chain_impact_winners_write_on_change_live_test.go":               "winnersLiveExec, the raw-SQL seed of the winners and audit family: each raw write of a finding fact is a scoped plant, the writer and maintainer run armed",
	"internal/storage/postgres/supply_chain_impact_winners_full_chunked_differential_live_test.go":     "the differential seed plants frozen finding facts (plus stale-supports, orphan, and fact-rewrite dirt) in scoped windows (the chunked-full and legacy reads run armed)",
	"internal/storage/postgres/supply_chain_impact_fact_write_stop_role_live_test.go":                  "the armed-check subtest reads the disabled trigger in a SeedFindingFacts-scoped window (no plant; proves Refresh answers from pg_trigger, not a constant), the writer paths run armed",
	"internal/query/supply/chain/impact/grouped_inventory_postgres_live_test.go":                       "groupedLiveFact plants each frozen finding fact (and the correlation rows beside it) in a scoped window; every reader, the backfill, and the winners rebuild run armed",
	"internal/query/supply/chain/impact/suppression_paths_performance_live_test.go":                    "seedSuppressionPathsFacts plants the frozen source and operator finding bulks in one scoped window; the backfill, the rebuild, and every read under test run armed",
	"internal/query/supply/chain/runtime_filter_live_test.go":                                          "the scoped runtime-filter proof plants frozen finding facts inside its rolled-back transaction on the shared DSN (whole-test disarm; a scoped re-arm would wait on the test's own uncommitted fact writes)",
	"internal/query/supply/chain/runtime_filter_plan_live_test.go":                                     "the query-plan proof plants frozen finding facts inside its rolled-back transaction on the shared DSN (whole-test disarm; a scoped re-arm would wait on the test's own uncommitted fact writes)",
	"internal/query/supply/chain/runtime_filter_workload_id_shape_live_test.go":                        "the workload-id shape proof plants a frozen finding fact inside its rolled-back transaction on the shared DSN (whole-test disarm; a scoped re-arm would wait on the test's own uncommitted fact writes)",
	"internal/query/supply/chain/suppression_authority_live_test.go":                                   "the suppression-authority parity proof plants frozen finding facts inside its rolled-back transaction on the shared DSN (whole-test disarm; a scoped re-arm would wait on the test's own uncommitted fact writes)",
	"internal/storage/postgres/gomodules/fence_holders_live_test.go":                                   "seedFindingHolder plants holder finding facts in a scoped window (the fence's supports-readiness backfill then fills supports; the fence and the reopen run armed)",
	"internal/storage/postgres/repository_retirements_derived_live_test.go":                            "the winners-dirty capture proof plants one derived finding fact in a scoped window (the fence and the purge run armed)",
	"cmd/ifa/enqueue_advisory_groups_supports_live_test.go":                                            "the contrast cell's facts-only admission plants finding facts in a scoped window (the supports admission and the dirty-fence assertions run armed)",
	"internal/storage/postgres/nvd_window_ownership_live_test.go":                                      "the window commits stream finding envelopes as the winners fence input in a scoped window (the trigger gates only the finding inserts; ownership, cursor and skip logic run armed)",
	"internal/storage/postgres/supply_chain_impact_out_of_stamp_live_test.go":                          "the drift-row tombstone retires one frozen finding fact in a scoped window (the old-writer fence still marks, the backfill drains, and the probes run armed)",
	"internal/storage/postgres/supply_chain_impact_winners_landing_multibatch_interleave_live_test.go": "the concurrent writer phase is disarmed and re-armed with a check (per-pass scoped windows would re-arm under each other: the stop is global catalog state); the capture, fence, and staging triggers still fire, and setup and drain assertions run disarmed against winners/staging state, not the finding gate",
	"internal/storage/postgres/supply_chain_impact_supports_fence_privilege_live_test.go":              "the fence-function posture proof plants one old-writer finding fact on an armed isolated clone in a scoped window (the fence trigger under test stays enabled; the posture reads run armed)",
	"internal/query/winners_read_default_env_live_test.go":                                             "the combined-count grouping-sets parity subtest plants frozen finding facts in a scoped SeedFindingFacts window (the winners, supports, and legacy parity reads run armed)",
}

var disarmCall = regexp.MustCompile(`\b(SeedFindingFacts|DisarmFindingWriteStopForTest|DisarmFindingWriteStop|ArmFindingWriteStop)\(`)

// findingWriteStopCallerFiles returns the root-relative Go files under root that call a
// disarm form, excluding this package's own implementation and its tests. Comments are
// removed first, so a mention in prose is not a call.
func findingWriteStopCallerFiles(root string) ([]string, error) {
	lineComment := regexp.MustCompile(`(?m)//.*$`)
	blockComment := regexp.MustCompile(`(?s)/\*.*?\*/`)
	var files []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "vendor", "testdata", "node_modules", ".git":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "internal/testutil/postgresproof/finding_write_stop") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		code := blockComment.ReplaceAllString(string(raw), "")
		code = lineComment.ReplaceAllString(code, "")
		if disarmCall.MatchString(code) {
			files = append(files, rel)
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

// TestFindingWriteStopCallersAreAllowlisted is the GREEN half: every file that disarms the
// stop is listed with a reason, and every listed file still disarms it.
func TestFindingWriteStopCallersAreAllowlisted(t *testing.T) {
	t.Parallel()

	files, err := findingWriteStopCallerFiles(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("scan the Go tree: %v", err)
	}
	found := make(map[string]bool, len(files))
	for _, file := range files {
		found[file] = true
		reason, listed := findingWriteStopCallers[file]
		switch {
		case !listed:
			t.Errorf("%s disarms the finding write stop and is not in the allowlist: seed with SeedFindingFacts around the plant and add the file with a one-line reason", file)
		case strings.TrimSpace(reason) == "":
			t.Errorf("%s is in the allowlist with an empty reason", file)
		}
	}
	for file := range findingWriteStopCallers {
		if !found[file] {
			t.Errorf("allowlist entry %s no longer disarms the finding write stop: delete it, the list is shrink-only", file)
		}
	}
}

// TestFindingWriteStopCallerScanCatchesPlantedCallers is the RED half: each planted file that
// calls a disarm form is reported, and look-alikes (a comment, a test-name suffix, the helper's
// own file) are not.
func TestFindingWriteStopCallerScanCatchesPlantedCallers(t *testing.T) {
	t.Parallel()

	files := map[string]struct {
		body string
		want bool
	}{
		"scoped.go":         {"package x\nfunc f() { postgresproof.SeedFindingFacts(t, db, func() {}) }\n", true},
		"whole_test.go":     {"package x\nfunc f() { postgresproof.DisarmFindingWriteStopForTest(t, db) }\n", true},
		"raw_disarm.go":     {"package x\nfunc f() { _ = postgresproof.DisarmFindingWriteStop(ctx, db) }\n", true},
		"raw_arm.go":        {"package x\nfunc f() { _ = postgresproof.ArmFindingWriteStop(ctx, db) }\n", true},
		"comment_only.go":   {"package x\n// calls SeedFindingFacts(t, db, f) in prose\n/* DisarmFindingWriteStop( */\n", false},
		"other_function.go": {"package x\nfunc f() { postgresproof.FindingWriteStopArmed(ctx, db) }\n", false},
		"similar_name.go":   {"package x\nfunc f() { MySeedFindingFactsHelper(t) }\n", false},
	}
	root := t.TempDir()
	for name, file := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(file.body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	found, err := findingWriteStopCallerFiles(root)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	got := make(map[string]bool, len(found))
	for _, f := range found {
		got[f] = true
	}
	for name, file := range files {
		if got[name] != file.want {
			t.Errorf("%s reported = %v, want %v", name, got[name], file.want)
		}
	}
}
