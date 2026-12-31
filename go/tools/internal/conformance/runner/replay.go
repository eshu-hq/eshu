// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	sdkconformance "github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance"
	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa/familyodu"
	gcpsynth "github.com/eshu-hq/eshu/go/tools/internal/synth/gcp"
)

// ReplayOptions configures RunReplay.
type ReplayOptions struct {
	RepoRoot     string
	CassettePath string
	SpecPath     string
}

// RunReplay executes the Docker-free offline conformance suite:
//  1. Dynamic fact-kind JSON schema compilation and valid/invalid fixture checks
//     for every kind registered in fixturepack.Kinds().
//  2. Typed factschema encode/decode round-trip verification on synthetic
//     demo-org GCP envelopes and catalog scenarios.
//  3. Catalog payload schema verification across all registered scenarios.
//  4. Offline starter cassette conformance replay via conformance.Run.
func RunReplay(_ context.Context, opts ReplayOptions) (SuiteReport, error) {
	suiteStart := time.Now()
	report := SuiteReport{Suite: "replay"}

	report.Add(runFixturePackSchemasCheck())
	report.Add(runTypedRoundTripCheck())
	report.Add(runCatalogSchemasCheck())
	report.Add(runStarterReplayCheck(opts))
	report.Add(runCorrelationDSLReplayCheck(opts.RepoRoot))

	report.Finalize(suiteStart)
	if !report.Passed() {
		return report, fmt.Errorf("replay conformance failed (%d check(s) failed)", failedCount(report))
	}
	return report, nil
}

func runFixturePackSchemasCheck() CheckResult {
	start := time.Now()
	kinds := append([]string(nil), fixturepack.Kinds()...)
	sort.Strings(kinds)
	if len(kinds) == 0 {
		return CheckResult{
			Name:       "fixturepack-schemas",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      "fixturepack.Kinds() returned zero fact kinds",
		}
	}

	var failures []string
	validChecked, invalidChecked := 0, 0
	for _, kind := range kinds {
		rawSchema, ok := fixturepack.SchemaFor(kind)
		if !ok {
			failures = append(failures, fmt.Sprintf("%s: missing embedded schema", kind))
			continue
		}
		if err := sdkconformance.CompileSchema(rawSchema); err != nil {
			failures = append(failures, fmt.Sprintf("%s: compile schema: %v", kind, err))
			continue
		}

		schemaMap := map[string]json.RawMessage{kind: rawSchema}
		if valid, ok := fixturepack.ValidPayload(kind); ok {
			validChecked++
			res := sdkcollector.Result{Facts: []sdkcollector.Fact{{
				Kind:          kind,
				SchemaVersion: "1.0.0",
				StableKey:     "valid:" + kind,
				Payload:       valid,
			}}}
			if err := sdkconformance.ValidatePayloadSchemas(schemaMap, res); err != nil {
				failures = append(failures, fmt.Sprintf("%s: valid fixture rejected: %v", kind, err))
			}
		} else {
			failures = append(failures, fmt.Sprintf("%s: missing valid fixture payload", kind))
		}

		if invalid, ok := fixturepack.InvalidPayload(kind); ok {
			invalidChecked++
			res := sdkcollector.Result{Facts: []sdkcollector.Fact{{
				Kind:          kind,
				SchemaVersion: "1.0.0",
				StableKey:     "invalid:" + kind,
				Payload:       invalid,
			}}}
			if err := sdkconformance.ValidatePayloadSchemas(schemaMap, res); err == nil {
				failures = append(failures, fmt.Sprintf("%s: invalid fixture unexpectedly passed validation", kind))
			}
		} else {
			failures = append(failures, fmt.Sprintf("%s: missing invalid fixture payload", kind))
		}
	}

	if len(failures) > 0 {
		return CheckResult{
			Name:       "fixturepack-schemas",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Detail:     fmt.Sprintf("checked %d fact kinds", len(kinds)),
			Error:      strings.Join(failures, "; "),
		}
	}
	return CheckResult{
		Name:       "fixturepack-schemas",
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("validated %d fact kinds (%d valid accepted, %d invalid rejected)", len(kinds), validChecked, invalidChecked),
	}
}

func runTypedRoundTripCheck() CheckResult {
	start := time.Now()
	envelopes, err := gcpsynth.DemoOrgFactEnvelopes(gcpsynth.DefaultDemoOrgProfile())
	if err != nil {
		return CheckResult{
			Name:       "typed-factschema-roundtrip",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("generate demo-org GCP envelopes: %v", err),
		}
	}
	if len(envelopes) == 0 {
		return CheckResult{
			Name:       "typed-factschema-roundtrip",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      "demo-org GCP generator produced zero envelopes",
		}
	}
	demoScenario := familyodu.Odu{Name: "demo-org-gcp", Facts: envelopes}
	if err := ifa.RoundTripTypedPayloads(demoScenario); err != nil {
		return CheckResult{
			Name:       "typed-factschema-roundtrip",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      err.Error(),
		}
	}

	catalogChecked := 0
	for _, entry := range ifa.Catalog() {
		if len(entry.Odu.Facts) == 0 || !allFactsSupportGCPRoundTrip(entry.Odu) {
			continue
		}
		if err := ifa.RoundTripTypedPayloads(entry.Odu); err != nil {
			return CheckResult{
				Name:       "typed-factschema-roundtrip",
				Status:     StatusFailed,
				DurationMs: time.Since(start).Milliseconds(),
				Error:      fmt.Sprintf("catalog scenario %q: %v", entry.Odu.Name, err),
			}
		}
		catalogChecked++
	}

	return CheckResult{
		Name:       "typed-factschema-roundtrip",
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("verified %d demo-org facts and %d catalog scenario(s) byte-identical", len(envelopes), catalogChecked),
	}
}

func runCatalogSchemasCheck() CheckResult {
	start := time.Now()
	allSchemas := fixturepack.Schemas()
	catalog := ifa.Catalog()
	if len(catalog) == 0 {
		return CheckResult{
			Name:       "catalog-payload-schemas",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      "catalog returned zero scenarios",
		}
	}

	scenariosValidated := 0
	factsValidated := 0
	var skippedScenarios []string
	var failures []string
	for _, entry := range catalog {
		rawSchemas := map[string]json.RawMessage{}
		var factsToCheck []sdkcollector.Fact
		for _, env := range entry.Odu.Facts {
			schema, ok := allSchemas[env.FactKind]
			if !ok {
				continue
			}
			rawSchemas[env.FactKind] = schema
			factsToCheck = append(factsToCheck, sdkcollector.Fact{
				Kind:          env.FactKind,
				SchemaVersion: env.SchemaVersion,
				StableKey:     env.StableFactKey,
				ObservedAt:    env.ObservedAt,
				Payload:       env.Payload,
			})
		}
		if len(factsToCheck) == 0 {
			skippedScenarios = append(skippedScenarios, entry.Odu.Name)
			continue
		}
		scenariosValidated++
		factsValidated += len(factsToCheck)
		if err := sdkconformance.ValidatePayloadSchemas(rawSchemas, sdkcollector.Result{Facts: factsToCheck}); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", entry.Odu.Name, err))
		}
	}

	if len(failures) > 0 {
		return CheckResult{
			Name:       "catalog-payload-schemas",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      strings.Join(failures, "; "),
		}
	}
	detail := fmt.Sprintf("validated %d schema-backed facts across all %d catalog scenarios", factsValidated, len(catalog))
	if len(skippedScenarios) > 0 {
		sort.Strings(skippedScenarios)
		detail = fmt.Sprintf(
			"validated %d schema-backed facts across %d/%d catalog scenarios (skipped %d with no schema-backed facts: %s)",
			factsValidated, scenariosValidated, len(catalog), len(skippedScenarios), strings.Join(skippedScenarios, ", "),
		)
	}
	return CheckResult{
		Name:       "catalog-payload-schemas",
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     detail,
	}
}

func runStarterReplayCheck(opts ReplayOptions) CheckResult {
	start := time.Now()
	cassettePath := strings.TrimSpace(opts.CassettePath)
	specPath := strings.TrimSpace(opts.SpecPath)
	if cassettePath == "" || specPath == "" {
		repoRoot := opts.RepoRoot
		if repoRoot == "" {
			var err error
			repoRoot, err = stack.FindRepoRoot("")
			if err != nil {
				return CheckResult{
					Name:       "starter-offline-replay",
					Status:     StatusFailed,
					DurationMs: time.Since(start).Milliseconds(),
					Error:      fmt.Sprintf("locate starter conformance fixtures: %v", err),
				}
			}
		}
		if cassettePath == "" {
			cassettePath = filepath.Join(repoRoot, "go", "tools", "internal", "conformance", "testdata", "starter-cassette.json")
		}
		if specPath == "" {
			specPath = filepath.Join(repoRoot, "go", "tools", "internal", "conformance", "testdata", "starter-spec.yaml")
		}
	}

	rep, err := conformance.Run(cassettePath, specPath)
	if err != nil {
		return CheckResult{
			Name:       "starter-offline-replay",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      err.Error(),
		}
	}
	if len(rep.Findings) == 0 {
		return CheckResult{
			Name:       "starter-offline-replay",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      "starter conformance replay returned zero findings",
		}
	}
	if rep.Failed() {
		var buf bytes.Buffer
		rep.Write(&buf)
		return CheckResult{
			Name:       "starter-offline-replay",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      strings.TrimSpace(buf.String()),
		}
	}
	return CheckResult{
		Name:       "starter-offline-replay",
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("%d offline graph assertions passed", len(rep.Findings)),
	}
}

func runCorrelationDSLReplayCheck(repoRoot string) CheckResult {
	start := time.Now()
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{RepoRoot: repoRoot})
	if err != nil {
		detail := err.Error()
		if failed := failedCount(report); failed > 0 {
			detail = fmt.Sprintf("%s (%d correlation-dsl cell(s) failed)", detail, failed)
		}
		return CheckResult{
			Name:       "correlation-dsl",
			Status:     StatusFailed,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      detail,
		}
	}
	return CheckResult{
		Name:       "correlation-dsl",
		Status:     StatusPassed,
		DurationMs: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("%d Docker-free correlation-pack/v1 cells passed", len(report.Checks)),
	}
}

func allFactsSupportGCPRoundTrip(scenario familyodu.Odu) bool {
	for _, env := range scenario.Facts {
		switch env.FactKind {
		case factschema.FactKindGCPCloudResource,
			factschema.FactKindGCPCloudRelationship,
			factschema.FactKindGCPCollectionWarning,
			factschema.FactKindGCPDNSRecord,
			factschema.FactKindGCPIAMPolicyObservation:
		default:
			return false
		}
	}
	return true
}

func failedCount(r SuiteReport) int {
	_, failed, _ := r.Counts()
	return failed
}
