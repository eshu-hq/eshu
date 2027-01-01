// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
	"gopkg.in/yaml.v3"
)

type correlationDSLCorpus struct {
	SchemaVersion int                     `yaml:"schema_version"`
	ValidPacks    []string                `yaml:"valid_packs"`
	InvalidPacks  []string                `yaml:"invalid_packs"`
	Positive      []correlationDSLCase    `yaml:"positive"`
	Negative      []correlationDSLCase    `yaml:"negative"`
	Ambiguous     []correlationDSLCase    `yaml:"ambiguous"`
	Retraction    []correlationDSLRetract `yaml:"retraction"`
}

type correlationDSLCase struct {
	ID                string               `yaml:"id"`
	Pack              string               `yaml:"pack"`
	Facts             []correlationDSLFact `yaml:"facts"`
	ExpectIntentKinds []string             `yaml:"expect_intent_kinds"`
	ExpectTruthLevel  string               `yaml:"expect_truth_level"`
	ExpectClamped     bool                 `yaml:"expect_clamped"`
	ExpectState       string               `yaml:"expect_state"`
	ExpectReason      string               `yaml:"expect_reason"`
}

type correlationDSLRetract struct {
	ID                    string               `yaml:"id"`
	Pack                  string               `yaml:"pack"`
	InitialFacts          []correlationDSLFact `yaml:"initial_facts"`
	RemainingFacts        []correlationDSLFact `yaml:"remaining_facts"`
	RetractLeftID         string               `yaml:"retract_left_id"`
	SiblingLeftID         string               `yaml:"sibling_left_id"`
	ExpectedRetractionKey string               `yaml:"expected_retraction_key"`
	ExpectedRetractedKeys []string             `yaml:"expected_retracted_keys"`
}

type correlationDSLFact struct {
	ID         string         `yaml:"id"`
	Kind       string         `yaml:"kind"`
	ScopeID    string         `yaml:"scope_id"`
	Attributes map[string]any `yaml:"attributes"`
	Stale      bool           `yaml:"stale"`
	TruthLevel string         `yaml:"truth_level"`
	Tombstone  bool           `yaml:"tombstone"`
}

type correlationDSLRun struct {
	root             string
	corpus           correlationDSLCorpus
	targetPack       string
	targetName       string
	targetBytes      []byte
	bundled          bool
	packCache        map[string]pack.Pack
	invalidPacks     []string
	invalidPackBytes [][]byte
}

func loadCorrelationDSLRun(opts CorrelationDSLOptions) (*correlationDSLRun, error) {
	packPath := strings.TrimSpace(opts.PackPath)
	fixturesPath := strings.TrimSpace(opts.FixturesPath)
	if fixturesPath != "" && packPath == "" {
		return nil, fmt.Errorf("-fixtures requires -pack")
	}
	if packPath != "" {
		return loadExternalCorrelationDSLRun(opts, packPath, fixturesPath)
	}

	root, err := resolveCorrelationDSLRoot(opts)
	if err != nil {
		return nil, err
	}
	corpusPath := filepath.Join(root, "corpus.yaml")
	corpus, err := readCorrelationDSLCorpus(corpusPath)
	if err != nil {
		return nil, err
	}
	if len(corpus.ValidPacks) == 0 {
		return nil, fmt.Errorf("bundled correlation-dsl corpus %s lists zero valid packs", corpusPath)
	}
	if strings.TrimSpace(opts.CorpusDir) == "" {
		repoRoot := strings.TrimSpace(opts.RepoRoot)
		if repoRoot == "" {
			repoRoot, err = stack.FindRepoRoot("")
			if err != nil {
				return nil, fmt.Errorf("locate repo root for first-party correlation packs: %w", err)
			}
		}
		if err := appendFirstPartyPacksToCorpus(repoRoot, &corpus); err != nil {
			return nil, err
		}
		if err := appendBundledAWSPacksToCorpus(repoRoot, &corpus); err != nil {
			return nil, err
		}
	}
	return &correlationDSLRun{
		root:         root,
		corpus:       corpus,
		packCache:    map[string]pack.Pack{},
		bundled:      true,
		invalidPacks: append([]string(nil), corpus.InvalidPacks...),
	}, nil
}

func loadExternalCorrelationDSLRun(opts CorrelationDSLOptions, packPath, fixturesPath string) (*correlationDSLRun, error) {
	absPack, err := filepath.Abs(packPath)
	if err != nil {
		return nil, fmt.Errorf("resolve -pack path: %w", err)
	}
	// #nosec G304 -- offline conformance CLI reads the operator-supplied -pack YAML file
	data, err := os.ReadFile(absPack)
	if err != nil {
		return nil, fmt.Errorf("read -pack %s: %w", absPack, err)
	}
	run := &correlationDSLRun{
		targetPack:  absPack,
		targetBytes: data,
		packCache:   map[string]pack.Pack{},
	}
	if decoded, decodeErr := pack.Decode(data); decodeErr == nil {
		run.targetName = decoded.Metadata.Name
	}

	if fixturesPath == "" {
		fixturesPath = discoverCompanionFixtures(absPack)
	}
	if fixturesPath == "" {
		return nil, fmt.Errorf("-pack %s has no companion fixtures; pass -fixtures or place <pack>.fixtures.yaml beside the pack", absPack)
	}
	fixtureCorpus, fixtureRoot, err := loadCompanionFixtures(fixturesPath, absPack)
	if err != nil {
		return nil, err
	}
	run.root = fixtureRoot
	run.corpus = fixtureCorpus
	if len(fixtureCorpus.InvalidPacks) > 0 {
		run.invalidPacks = append([]string(nil), fixtureCorpus.InvalidPacks...)
	} else {
		run.invalidPackBytes = syntheticInvalidCorrelationPacks()
	}
	if err := run.filterCorpusToTargetPack(); err != nil {
		return nil, err
	}
	return run, nil
}

func (r *correlationDSLRun) filterCorpusToTargetPack() error {
	var err error
	r.corpus.Positive, err = r.filterCases(r.corpus.Positive)
	if err != nil {
		return err
	}
	r.corpus.Negative, err = r.filterCases(r.corpus.Negative)
	if err != nil {
		return err
	}
	r.corpus.Ambiguous, err = r.filterCases(r.corpus.Ambiguous)
	if err != nil {
		return err
	}
	filtered := r.corpus.Retraction[:0]
	for _, tc := range r.corpus.Retraction {
		ok, matchErr := r.caseTargetsTargetPack(tc.Pack)
		if matchErr != nil {
			return matchErr
		}
		if ok {
			if r.targetPack != "" {
				tc.Pack = r.targetPack
			}
			filtered = append(filtered, tc)
		}
	}
	r.corpus.Retraction = filtered
	return nil
}

func (r *correlationDSLRun) filterCases(cases []correlationDSLCase) ([]correlationDSLCase, error) {
	out := make([]correlationDSLCase, 0, len(cases))
	for _, tc := range cases {
		ok, err := r.caseTargetsTargetPack(tc.Pack)
		if err != nil {
			return nil, err
		}
		if ok {
			if r.targetPack != "" {
				tc.Pack = r.targetPack
			}
			out = append(out, tc)
		}
	}
	return out, nil
}

func (r *correlationDSLRun) caseTargetsTargetPack(rel string) (bool, error) {
	if r.targetPack == "" {
		return true, nil
	}
	path := r.resolvePath(rel)
	if rel == r.targetPack || path == r.targetPack {
		return true, nil
	}
	if r.targetName == "" {
		return false, nil
	}
	p, _, err := r.loadPack(rel)
	if err != nil {
		return false, fmt.Errorf("resolve fixture pack %s: %w", rel, err)
	}
	return p.Metadata.Name == r.targetName, nil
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

func readCorrelationDSLCorpus(path string) (correlationDSLCorpus, error) {
	// #nosec G304 -- offline conformance CLI reads the local corpus YAML manifest
	data, err := os.ReadFile(path)
	if err != nil {
		return correlationDSLCorpus{}, fmt.Errorf("read correlation-dsl corpus %s: %w", path, err)
	}
	var corpus correlationDSLCorpus
	if err := yaml.Unmarshal(data, &corpus); err != nil {
		return correlationDSLCorpus{}, fmt.Errorf("decode correlation-dsl corpus %s: %w", path, err)
	}
	if corpus.SchemaVersion != 0 && corpus.SchemaVersion != 1 {
		return correlationDSLCorpus{}, fmt.Errorf("correlation-dsl corpus %s has unsupported schema_version %d", path, corpus.SchemaVersion)
	}
	return corpus, nil
}

func discoverCompanionFixtures(packPath string) string {
	dir := filepath.Dir(packPath)
	base := filepath.Base(packPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	candidates := []string{
		packPath + ".fixtures.yaml",
		filepath.Join(dir, stem+".fixtures.yaml"),
		filepath.Join(dir, stem+".fixtures"),
		filepath.Join(dir, "fixtures.yaml"),
		filepath.Join(dir, "corpus.yaml"),
	}
	for _, candidate := range candidates {
		if st, err := os.Stat(candidate); err == nil {
			if st.IsDir() {
				for _, name := range []string{"corpus.yaml", "fixtures.yaml", "cases.yaml"} {
					nested := filepath.Join(candidate, name)
					if _, err := os.Stat(nested); err == nil {
						return nested
					}
				}
				continue
			}
			return candidate
		}
	}
	return ""
}

func loadCompanionFixtures(fixturesPath, packPath string) (correlationDSLCorpus, string, error) {
	abs, err := filepath.Abs(fixturesPath)
	if err != nil {
		return correlationDSLCorpus{}, "", fmt.Errorf("resolve -fixtures path: %w", err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return correlationDSLCorpus{}, "", fmt.Errorf("stat fixtures %s: %w", abs, err)
	}
	path := abs
	root := filepath.Dir(abs)
	if st.IsDir() {
		root = abs
		found := ""
		for _, name := range []string{"corpus.yaml", "fixtures.yaml", "cases.yaml"} {
			candidate := filepath.Join(abs, name)
			if _, err := os.Stat(candidate); err == nil {
				found = candidate
				break
			}
		}
		if found == "" {
			return correlationDSLCorpus{}, "", fmt.Errorf("fixtures dir %s has no corpus.yaml, fixtures.yaml, or cases.yaml", abs)
		}
		path = found
	}
	corpus, err := readCorrelationDSLCorpus(path)
	if err != nil {
		return correlationDSLCorpus{}, "", err
	}
	defaultPack := packPath
	for i := range corpus.Positive {
		if corpus.Positive[i].Pack == "" {
			corpus.Positive[i].Pack = defaultPack
		}
	}
	for i := range corpus.Negative {
		if corpus.Negative[i].Pack == "" {
			corpus.Negative[i].Pack = defaultPack
		}
	}
	for i := range corpus.Ambiguous {
		if corpus.Ambiguous[i].Pack == "" {
			corpus.Ambiguous[i].Pack = defaultPack
		}
	}
	for i := range corpus.Retraction {
		if corpus.Retraction[i].Pack == "" {
			corpus.Retraction[i].Pack = defaultPack
		}
	}
	if len(corpus.ValidPacks) == 0 {
		corpus.ValidPacks = []string{packPath}
	}
	return corpus, root, nil
}

func (r *correlationDSLRun) resolvePath(rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(r.root, rel)
}

func (r *correlationDSLRun) loadPack(rel string) (pack.Pack, []byte, error) {
	path := r.resolvePath(rel)
	if r.targetPack != "" && (rel == r.targetPack || path == r.targetPack) {
		p, err := pack.Decode(r.targetBytes)
		if err != nil {
			return pack.Pack{}, r.targetBytes, fmt.Errorf("decode pack %s: %w", path, err)
		}
		return p, r.targetBytes, nil
	}
	if cached, ok := r.packCache[path]; ok {
		// #nosec G304 -- offline conformance CLI reads local pack YAML files from the configured corpus
		data, err := os.ReadFile(path)
		if err != nil {
			return pack.Pack{}, nil, fmt.Errorf("read pack %s: %w", path, err)
		}
		return cached, data, nil
	}
	// #nosec G304 -- offline conformance CLI reads local pack YAML files from the configured corpus
	data, err := os.ReadFile(path)
	if err != nil {
		return pack.Pack{}, nil, fmt.Errorf("read pack %s: %w", path, err)
	}
	p, err := pack.Decode(data)
	if err != nil {
		return pack.Pack{}, data, fmt.Errorf("decode pack %s: %w", path, err)
	}
	r.packCache[path] = p
	return p, data, nil
}

func factsFromFixture(in []correlationDSLFact) []evaluator.Fact {
	out := make([]evaluator.Fact, 0, len(in))
	for _, f := range in {
		if f.Tombstone {
			continue
		}
		out = append(out, evaluator.Fact{
			ID:         f.ID,
			Kind:       f.Kind,
			ScopeID:    f.ScopeID,
			Attributes: f.Attributes,
			Stale:      f.Stale,
			TruthLevel: pack.TruthLevel(f.TruthLevel),
		})
	}
	return out
}

func graphIntentKinds() map[evaluator.IntentKind]struct{} {
	return map[evaluator.IntentKind]struct{}{
		evaluator.IntentNode:           {},
		evaluator.IntentEdge:           {},
		evaluator.IntentNodeProperties: {},
		evaluator.IntentFinding:        {},
	}
}

func isGraphIntent(kind evaluator.IntentKind) bool {
	_, ok := graphIntentKinds()[kind]
	return ok
}

func countGraphWrites(res evaluator.Result) int {
	n := 0
	for _, in := range res.Intents {
		if isGraphIntent(in.Kind) {
			n++
		}
	}
	return n
}
