// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	sdkconf "github.com/eshu-hq/eshu-sdk/rulepack/conformance"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
)

// Correlation DSL cell names in canonical execution order.
const (
	CellSchemaValidation    = sdkconf.CellSchemaValidation
	CellPositiveAdmission   = sdkconf.CellPositiveAdmission
	CellNegativeSuppression = sdkconf.CellNegativeSuppression
	CellAmbiguousAbstention = sdkconf.CellAmbiguousAbstention
	CellDeterminism         = sdkconf.CellDeterminism
	CellRetractionLifecycle = sdkconf.CellRetractionLifecycle
)

var correlationDSLCells = sdkconf.Cells(sdkconf.Shard{})

const correlationDSLSuite = "correlation-dsl"

type (
	correlationDSLCorpus  = sdkconf.Corpus
	correlationDSLCase    = sdkconf.Case
	correlationDSLRetract = sdkconf.RetractCase
	correlationDSLFact    = sdkconf.FactFixture
)

// CorrelationDSLOptions configures RunCorrelationDSL.
type CorrelationDSLOptions struct {
	RepoRoot     string
	CorpusDir    string
	PackPath     string
	FixturesPath string
	Shard        Shard
}

// CorrelationDSLCells returns the ordered cell list for shard. When shard is
// unset, all six cells are returned. When shard is set, cells are partitioned
// round-robin with no implicit baseline.
func CorrelationDSLCells(shard Shard) []string {
	return sdkconf.Cells(sdkconf.Shard{Index: shard.Index, Total: shard.Total})
}

// RunCorrelationDSL executes the Docker-free correlation-pack/v1 conformance
// suite via github.com/eshu-hq/eshu-sdk/rulepack/conformance and attaches
// Eshu core's generic Cypher-writer fence verification on retraction cases.
func RunCorrelationDSL(ctx context.Context, opts CorrelationDSLOptions) (SuiteReport, error) {
	suiteStart := time.Now()
	report := SuiteReport{Suite: correlationDSLSuite}

	packPath := strings.TrimSpace(opts.PackPath)
	fixturesPath := strings.TrimSpace(opts.FixturesPath)
	if fixturesPath != "" && packPath == "" {
		report.Add(CheckResult{
			Name:       CellSchemaValidation,
			Status:     StatusFailed,
			DurationMs: time.Since(suiteStart).Milliseconds(),
			Error:      "-fixtures requires -pack",
		})
		report.Finalize(suiteStart)
		return report, fmt.Errorf("correlation-dsl conformance failed: -fixtures requires -pack")
	}

	sdkOpts := sdkconf.Options{
		PackPath:       packPath,
		FixturesPath:   fixturesPath,
		Shard:          sdkconf.Shard{Index: opts.Shard.Index, Total: opts.Shard.Total},
		RetractionHook: verifyCorrelationDSLWriters,
	}

	if packPath == "" {
		corpus, root, err := loadBundledCorrelationDSLCorpus(opts)
		if err != nil {
			report.Add(CheckResult{
				Name:       CellSchemaValidation,
				Status:     StatusFailed,
				DurationMs: time.Since(suiteStart).Milliseconds(),
				Error:      err.Error(),
			})
			report.Finalize(suiteStart)
			return report, fmt.Errorf("correlation-dsl conformance failed: %w", err)
		}
		sdkOpts.Corpus = &corpus
		sdkOpts.CorpusRoot = root
		sdkOpts.RequireAllIntentKinds = true
	}

	sdkReport, runErr := sdkconf.Run(ctx, sdkOpts)
	for _, c := range sdkReport.Checks {
		report.Add(CheckResult{
			Name:       c.Name,
			Status:     CheckStatus(c.Status),
			DurationMs: c.DurationMs,
			Detail:     c.Detail,
			Error:      translateSDKConformanceError(c.Error),
		})
	}
	report.Finalize(suiteStart)
	if runErr != nil {
		return report, wrapTranslatedConformanceError(runErr)
	}
	return report, nil
}

type translatedConformanceError struct {
	msg   string
	cause error
}

func (e translatedConformanceError) Error() string { return e.msg }
func (e translatedConformanceError) Unwrap() error { return e.cause }

func wrapTranslatedConformanceError(err error) error {
	if err == nil {
		return nil
	}
	translated := translateSDKConformanceError(err.Error())
	if translated == err.Error() {
		return err
	}
	return translatedConformanceError{msg: translated, cause: err}
}

func translateSDKConformanceError(msg string) string {
	return strings.ReplaceAll(msg, "pass FixturesPath", "pass -fixtures")
}

func loadBundledCorrelationDSLCorpus(opts CorrelationDSLOptions) (sdkconf.Corpus, string, error) {
	root, err := resolveCorrelationDSLRoot(opts)
	if err != nil {
		return sdkconf.Corpus{}, "", err
	}
	corpusPath := filepath.Join(root, "corpus.yaml")
	corpus, err := sdkconf.ReadCorpus(corpusPath)
	if err != nil {
		return sdkconf.Corpus{}, "", fmt.Errorf("read bundled correlation-dsl corpus: %w", err)
	}
	if len(corpus.ValidPacks) == 0 {
		return sdkconf.Corpus{}, "", fmt.Errorf("bundled correlation-dsl corpus %s lists zero valid packs", corpusPath)
	}
	if strings.TrimSpace(opts.CorpusDir) == "" {
		repoRoot := strings.TrimSpace(opts.RepoRoot)
		if repoRoot == "" {
			repoRoot, err = stack.FindRepoRoot("")
			if err != nil {
				return sdkconf.Corpus{}, "", fmt.Errorf("locate repo root for first-party correlation packs: %w", err)
			}
		}
		if err := appendFirstPartyPacksToCorpus(repoRoot, &corpus); err != nil {
			return sdkconf.Corpus{}, "", err
		}
		if err := appendBundledAWSPacksToCorpus(repoRoot, &corpus); err != nil {
			return sdkconf.Corpus{}, "", err
		}
		if err := appendBundledCodePacksToCorpus(repoRoot, &corpus); err != nil {
			return sdkconf.Corpus{}, "", err
		}
	}
	return corpus, root, nil
}

func resolveCorrelationDSLRoot(opts CorrelationDSLOptions) (string, error) {
	if dir := strings.TrimSpace(opts.CorpusDir); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", fmt.Errorf("resolve corpus dir: %w", err)
		}
		return abs, nil
	}
	return bundledCorrelationDSLDir(opts.RepoRoot)
}

func bundledCorrelationDSLDir(repoRoot string) (string, error) {
	root := strings.TrimSpace(repoRoot)
	if root == "" {
		var err error
		root, err = stack.FindRepoRoot("")
		if err != nil {
			return "", fmt.Errorf("locate bundled correlation-dsl corpus: %w", err)
		}
	}
	return filepath.Join(root, "go", "tools", "internal", "conformance", "testdata", "correlation-dsl"), nil
}

func verifyCorrelationDSLWriters(ctx context.Context, ev sdkconf.RetractionEvent) error {
	writers := newWriterGraph(ev.Pack)
	if err := writers.applyResult(ctx, ev.Initial); err != nil {
		return fmt.Errorf("generic writers initial apply: %w", err)
	}
	if err := writers.retractResult(ctx, ev.Initial, ev.Remaining, ev.RetractedTargetIDs, ev.SiblingTargetIDs); err != nil {
		return fmt.Errorf("generic writers retract: %w", err)
	}
	retractedKeySet := make(map[string]struct{}, len(ev.RetractedKeys))
	for _, key := range ev.RetractedKeys {
		retractedKeySet[key] = struct{}{}
	}
	for _, in := range ev.Remaining.Intents {
		if in.Kind == evaluator.IntentNodeProperties {
			if err := writers.assertPrimaryProvenance(intentNodeLabel(in), in.ID, false); err != nil {
				return err
			}
		}
	}
	for _, in := range ev.Initial.Intents {
		if in.Kind == evaluator.IntentNodeProperties {
			if _, retracted := retractedKeySet[in.RetractionKey]; retracted {
				if err := writers.assertPrimaryProvenance(intentNodeLabel(in), in.ID, true); err != nil {
					return err
				}
			}
		}
	}
	beforeReplayRetract := len(writers.exec.execute)
	if err := writers.retractResult(ctx, ev.Remaining, ev.Remaining, nil, ev.SiblingTargetIDs); err != nil {
		return fmt.Errorf("steady-state generic retract: %w", err)
	}
	if got := len(writers.exec.execute) - beforeReplayRetract; got != 0 {
		return fmt.Errorf("steady-state replay emitted %d generic retract statement(s), want 0", got)
	}
	return nil
}

func liveRetractionKeys(res evaluator.Result) map[string]struct{} {
	live := map[string]struct{}{}
	for _, in := range res.Intents {
		if isGraphIntent(in.Kind) && in.RetractionKey != "" {
			live[in.RetractionKey] = struct{}{}
		}
	}
	return live
}

func isGraphIntent(kind evaluator.IntentKind) bool {
	switch kind {
	case evaluator.IntentNode, evaluator.IntentEdge, evaluator.IntentNodeProperties, evaluator.IntentFinding:
		return true
	default:
		return false
	}
}

func intentNodeLabel(in evaluator.Intent) string {
	if strings.TrimSpace(in.Label) == "" {
		return correlationDSLDefaultLabel
	}
	return in.Label
}
