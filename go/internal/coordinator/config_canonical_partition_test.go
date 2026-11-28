// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// canonicalPartitionRow mirrors one row of the shared corpus in
// ../workflow/testdata/canonical_configuration_corpus.json.
type canonicalPartitionRow struct {
	Name   string `json:"name"`
	Raw    string `json:"raw"`
	Stored string `json:"stored"`
}

func loadCanonicalPartitionCorpus(t *testing.T) []canonicalPartitionRow {
	t.Helper()
	data, err := os.ReadFile("../workflow/testdata/canonical_configuration_corpus.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var doc struct {
		Rows []canonicalPartitionRow `json:"rows"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode corpus: %v", err)
	}
	if len(doc.Rows) == 0 {
		t.Fatal("corpus has no rows")
	}
	return doc.Rows
}

// loadedConfiguration returns the configuration LoadConfig hands the service
// for one scorecard instance (a kind with no kind validator of its own). A
// malformed activation document is rejected by Validate after canonicalization;
// for those the same parse and canonicalization LoadConfig runs before Validate
// supplies the loaded value.
func loadedConfiguration(t *testing.T, configuration string) string {
	t.Helper()
	if cfg, err := LoadConfig(canonicalLoadEnv("scorecard", configuration)); err == nil {
		return cfg.CollectorInstances[0].Configuration
	}
	instances, err := workflow.ParseDesiredCollectorInstancesJSON(canonicalLoadEnv("scorecard", configuration)("ESHU_COLLECTOR_INSTANCES_JSON"))
	if err != nil {
		t.Fatalf("ParseDesiredCollectorInstancesJSON() error = %v", err)
	}
	instances, err = canonicalCollectorInstances(instances)
	if err != nil {
		t.Fatalf("canonicalCollectorInstances() error = %v", err)
	}
	return instances[0].Configuration
}

// TestLoadConfigStartupVerdictMatchesStoredTextPartition is the #11722
// acceptance: for every corpus document, the activation verdict startup reaches
// on the configuration LoadConfig hands the service equals the verdict the
// scheduler reaches on the jsonb-stored text, and every selector the scheduler
// runs agrees on exactly one owner (the generic component scheduler when the
// verdict is true, the in-tree kind scheduler when it is false).
func TestLoadConfigStartupVerdictMatchesStoredTextPartition(t *testing.T) {
	t.Parallel()

	for _, row := range loadCanonicalPartitionCorpus(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			configuration, err := json.Marshal(json.RawMessage(row.Raw))
			if err != nil {
				t.Fatalf("raw corpus document is not JSON: %v", err)
			}
			loaded := loadedConfiguration(t, string(configuration))
			if again, dups, err := workflow.CanonicalCollectorConfiguration(loaded); err != nil || again != loaded || dups != 0 {
				t.Fatalf("loaded configuration %s is not a fixed point of the helper: (%s, %d, %v)", loaded, again, dups, err)
			}
			startup := isComponentActivationConfiguration(loaded)
			for _, selector := range allInstanceSelectors() {
				generic := selector.kind == ""
				kind := selector.kind
				if generic {
					kind = scope.CollectorPagerDuty // any kind: the generic selector ignores it
				}
				owns := selector.selects(selectorTestInstance(kind, row.Stored))
				if want := startup == generic; owns != want {
					t.Errorf("%s: selects(stored %s) = %v, want %v (startup verdict %v)",
						selector.name, row.Stored, owns, want, startup)
				}
			}
			if got := shouldScheduleComponentExtension(selectorTestInstance(scope.CollectorPagerDuty, row.Stored)); got != startup {
				t.Errorf("shouldScheduleComponentExtension(stored) = %v, startup verdict = %v", got, startup)
			}
		})
	}
}

// TestLoadConfigCanonicalPartitionCorpusReachesLoadConfig keeps the partition
// test honest: most corpus documents must pass through LoadConfig itself, so
// the fallback in loadedConfiguration cannot carry the whole corpus.
func TestLoadConfigCanonicalPartitionCorpusReachesLoadConfig(t *testing.T) {
	t.Parallel()

	reached := 0
	rows := loadCanonicalPartitionCorpus(t)
	for _, row := range rows {
		if _, err := LoadConfig(canonicalLoadEnv("scorecard", row.Raw)); err == nil {
			reached++
		}
	}
	if reached*2 < len(rows) {
		t.Fatalf("only %d of %d corpus documents load through LoadConfig", reached, len(rows))
	}
}
