// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdkconformance "github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa/throughput"
	"github.com/eshu-hq/eshu/go/tools/internal/perfcontract"
)

// LoadOptions configures RunLoad.
type LoadOptions struct {
	RepoRoot string
	Slots    []string
	Seed     uint64
}

// RunLoad runs performance-contract lockstep checks, scale-lab smoke schema
// compilation and small committed work-count equality across worker counts
// (N=1 vs N=4), and the bounded permit-pool saturation contract.
func RunLoad(ctx context.Context, opts LoadOptions) (SuiteReport, error) {
	suiteStart := time.Now()
	report := SuiteReport{Suite: "load"}

	if len(opts.Slots) == 0 {
		opts.Slots = []string{"small"}
	}
	if opts.Seed == 0 {
		opts.Seed = 4580
	}

	resolvedSlots, err := resolveLoadSlots(opts.Slots)
	if err != nil {
		return report, err
	}

	report.Add(runPerfContractCheck(opts.RepoRoot))
	for _, slot := range resolvedSlots {
		if !slot.Amplifiable() {
			report.Add(runSmokeSlotCheck(slot))
			continue
		}
		report.Add(runThroughputSlotCheck(ctx, slot, opts.Seed))
	}

	satStart := time.Now()
	satDetail, satErr := runPermitPoolSaturation(ctx)
	if satErr != nil {
		report.Add(CheckResult{
			Name:       "permit-pool-saturation",
			Status:     StatusFailed,
			DurationMs: time.Since(satStart).Milliseconds(),
			Error:      satErr.Error(),
		})
	} else {
		report.Add(CheckResult{
			Name:       "permit-pool-saturation",
			Status:     StatusPassed,
			DurationMs: time.Since(satStart).Milliseconds(),
			Detail:     satDetail,
		})
	}

	report.Finalize(suiteStart)
	if !report.Passed() {
		return report, fmt.Errorf("load conformance failed (%d check(s) failed)", failedCount(report))
	}
	return report, nil
}

func resolveLoadSlots(names []string) ([]ifa.ScaleSlot, error) {
	available := ifa.ScaleSlots()
	var out []ifa.ScaleSlot
	seen := map[string]bool{}
	for _, raw := range names {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		matched := false
		for _, slot := range available {
			if slot.Scale == token || slot.ID == token {
				if !seen[slot.ID] {
					out = append(out, slot)
					seen[slot.ID] = true
				}
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("unknown scale slot %q (available: smoke, small, medium, large, pathological)", token)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one scale slot is required")
	}
	return out, nil
}

func runPerfContractCheck(repoRoot string) CheckResult {
	start := time.Now()
	thresholds := perfcontract.ContractThresholds()
	if len(thresholds) == 0 {
		return CheckResult{
			Name:       "perf-contract-thresholds",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      "perfcontract.ContractThresholds() returned zero entries",
		}
	}
	if repoRoot == "" {
		root, err := stack.FindRepoRoot("")
		if err != nil {
			return CheckResult{
				Name:       "perf-contract-thresholds",
				Status:     StatusFailed,
				DurationMs: time.Since(start).Milliseconds(),
				Error:      fmt.Sprintf("locate repository root to verify published performance contract docs: %v", err),
			}
		}
		repoRoot = root
	}

	docCache := map[string]string{}
	var failures []string
	for _, th := range thresholds {
		if strings.TrimSpace(th.Name) == "" || strings.TrimSpace(th.Doc) == "" || strings.TrimSpace(th.Phrase) == "" {
			failures = append(failures, fmt.Sprintf("threshold %q has empty metadata", th.Name))
			continue
		}
		if th.Value < 0 {
			failures = append(failures, fmt.Sprintf("threshold %q has negative value %v", th.Name, th.Value))
		}
		if repoRoot == "" {
			continue
		}
		docText, ok := docCache[th.Doc]
		if !ok {
			// #nosec G304 -- th.Doc is a compile-time constant path inside the repository.
			raw, err := os.ReadFile(filepath.Join(repoRoot, th.Doc))
			if err != nil {
				failures = append(failures, fmt.Sprintf("threshold %q: read %s: %v", th.Name, th.Doc, err))
				continue
			}
			docText = string(raw)
			docCache[th.Doc] = docText
		}
		if !strings.Contains(docText, th.Phrase) {
			failures = append(failures, fmt.Sprintf("threshold %q: phrase %q missing from %s", th.Name, th.Phrase, th.Doc))
		}
	}

	if len(failures) > 0 {
		return CheckResult{
			Name:       "perf-contract-thresholds",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      strings.Join(failures, "; "),
		}
	}
	return CheckResult{
		Name:       "perf-contract-thresholds",
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("verified %d published performance contract thresholds across %d docs", len(thresholds), len(docCache)),
	}
}

func runSmokeSlotCheck(slot ifa.ScaleSlot) CheckResult {
	start := time.Now()
	name := "slot-" + slot.Scale
	if slot.Enforcement != perfcontract.EnforcementHermeticGate {
		return CheckResult{
			Name:       name,
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("smoke slot %q has enforcement %q, want %q", slot.ID, slot.Enforcement, perfcontract.EnforcementHermeticGate),
		}
	}
	kinds := fixturepack.Kinds()
	for _, kind := range kinds {
		raw, ok := fixturepack.SchemaFor(kind)
		if !ok {
			return CheckResult{
				Name:       name,
				Status:     StatusFailed,
				DurationMs: time.Since(start).Milliseconds(),
				Error:      fmt.Sprintf("missing schema for kind %q", kind),
			}
		}
		if err := sdkconformance.CompileSchema(raw); err != nil {
			return CheckResult{
				Name:       name,
				Status:     StatusFailed,
				DurationMs: time.Since(start).Milliseconds(),
				Error:      fmt.Sprintf("compile schema for %q: %v", kind, err),
			}
		}
	}
	return CheckResult{
		Name:       name,
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("slot=%s compiled %d fact-kind schemas", slot.ID, len(kinds)),
	}
}

func runThroughputSlotCheck(ctx context.Context, slot ifa.ScaleSlot, seed uint64) CheckResult {
	start := time.Now()
	name := "slot-" + slot.Scale

	r1, err := throughput.Run(ctx, ifa.FamilyGCP, slot, seed, 1)
	if err != nil {
		return CheckResult{
			Name:       name,
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("workers=1: %v", err),
		}
	}
	r4, err := throughput.Run(ctx, ifa.FamilyGCP, slot, seed, 4)
	if err != nil {
		return CheckResult{
			Name:       name,
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("workers=4: %v", err),
		}
	}
	if r1.ScopesCommitted != slot.Scopes || r4.ScopesCommitted != slot.Scopes {
		return CheckResult{
			Name:       name,
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("scopes committed mismatch: want %d, got N=1:%d N=4:%d", slot.Scopes, r1.ScopesCommitted, r4.ScopesCommitted),
		}
	}
	if r1.FactsCommitted <= 0 || r1.FactsCommitted != r4.FactsCommitted {
		return CheckResult{
			Name:       name,
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("facts committed mismatch: N=1:%d N=4:%d", r1.FactsCommitted, r4.FactsCommitted),
		}
	}
	return CheckResult{
		Name:       name,
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("slot=%s scopes=%d facts=%d (N=1:%s N=4:%s)", slot.ID, r1.ScopesCommitted, r1.FactsCommitted, r1.Duration.Round(time.Millisecond), r4.Duration.Round(time.Millisecond)),
	}
}
