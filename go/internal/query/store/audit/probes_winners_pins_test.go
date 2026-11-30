// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

// winnersOnSetConfigVariants are the store probes whose route runs its read
// under a transaction-local jit = off (impact.withJITOff): the winners
// supplement and the supports image route of the impact list and aggregate,
// the grouped inventory's precise and image_ref routes
// (grouped_inventory_postgres.go), and the same list variants of every
// reachability row. Each reads set_config first, so before the Recorder
// answered set_config with its value the store stopped there and the read
// statement was never recorded.
func winnersOnSetConfigVariants() [][2]string {
	const list, aggregate = "supply_chain.impact_findings.list", "supply_chain.impact_findings.aggregate"
	out := [][2]string{
		{list, "gate on, image_ref"},
		{list, "gate on, precise profile"},
		{aggregate, "gate on, image_ref"},
		{aggregate, "gate on, precise profile"},
		{aggregate, "grouped inventory, precise profile"},
		{aggregate, "grouped inventory, image_ref"},
	}
	for _, capability := range reachabilityCapabilities {
		out = append(out,
			[2]string{capability, list + ", gate on, image_ref"},
			[2]string{capability, list + ", gate on, precise profile"})
	}
	return out
}

// TestWinnersOnVariantsReadPastSetConfig pins the 20 jit-off variants. GREEN:
// in each registered run, every set_config is followed by the read it set jit
// off for. RED: the same probe on a Recorder with the default answer off
// fails at set_config, so no set_config is followed by its read (the next
// statement, if any, is a later call's readiness or watermark read).
func TestWinnersOnVariantsReadPastSetConfig(t *testing.T) {
	byKey := map[[2]string][]storeRun{}
	for _, r := range registeredStoreRuns() {
		key := [2]string{r.probe.capability, r.probe.variant}
		byKey[key] = append(byKey[key], r)
	}
	variants := winnersOnSetConfigVariants()
	if len(variants) != 20 {
		t.Fatalf("pinned %d winners-on variants, want the ruled 20", len(variants))
	}
	for _, key := range variants {
		runs := byKey[key]
		if len(runs) != 1 {
			t.Errorf("%s / %s is registered %d times, want once", key[0], key[1], len(runs))
			continue
		}
		if configs, reads := jitOffReads(runs[0].statements); configs == 0 || reads != configs {
			t.Errorf("GREEN: %s / %s: %d of %d set_config statements are followed by their read", key[0], key[1], reads, configs)
		}
		bare := &audit.Recorder{NoDefault: true}
		runs[0].probe.run(context.Background(), bare)
		if configs, reads := jitOffReads(bare.Statements()); configs == 0 || reads != 0 {
			t.Errorf("RED: %s / %s on a Recorder with the default off: %d of %d set_config statements are followed by a read; want none",
				key[0], key[1], reads, configs)
		}
	}
}

// jitOffReads counts the set_config statements and those followed directly by
// a read: a statement that is not another set_config, the winners watermark,
// or the supports readiness predicate.
func jitOffReads(statements []audit.Statement) (configs, reads int) {
	for i, s := range statements {
		if !strings.Contains(s.SQL, "set_config(") {
			continue
		}
		configs++
		if i+1 < len(statements) {
			next := statements[i+1].SQL
			if !strings.Contains(next, "set_config(") && next != impact.SelectWinnersWatermarkQuery &&
				!strings.Contains(next, "supply_chain_impact_finding_supports_backfill") {
				reads++
			}
		}
	}
	return configs, reads
}
