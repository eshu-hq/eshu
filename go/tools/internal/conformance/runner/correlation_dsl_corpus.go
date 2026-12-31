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
	ID             string               `yaml:"id"`
	Pack           string               `yaml:"pack"`
	InitialFacts   []correlationDSLFact `yaml:"initial_facts"`
	RemainingFacts []correlationDSLFact `yaml:"remaining_facts"`
	RetractLeftID  string               `yaml:"retract_left_id"`
	SiblingLeftID  string               `yaml:"sibling_left_id"`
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
	root         string
	corpus       correlationDSLCorpus
	targetPack   string
	targetBytes  []byte
	bundled      bool
	packCache    map[string]pack.Pack
	invalidPacks []string
}

func loadCorrelationDSLRun(opts CorrelationDSLOptions) (*correlationDSLRun, error) {
	root, err := resolveCorrelationDSLRoot(opts)
	if err != nil {
		return nil, err
	}
	run := &correlationDSLRun{
		root:      root,
		packCache: map[string]pack.Pack{},
		bundled:   strings.TrimSpace(opts.PackPath) == "",
	}

	corpusPath := filepath.Join(root, "corpus.yaml")
	corpus, err := readCorrelationDSLCorpus(corpusPath)
	if err != nil && run.bundled {
		return nil, err
	}
	if err == nil {
		run.corpus = corpus
		run.invalidPacks = append([]string(nil), corpus.InvalidPacks...)
	}

	if run.bundled {
		if len(run.corpus.ValidPacks) == 0 {
			return nil, fmt.Errorf("bundled correlation-dsl corpus %s lists zero valid packs", corpusPath)
		}
		return run, nil
	}

	packPath, err := filepath.Abs(opts.PackPath)
	if err != nil {
		return nil, fmt.Errorf("resolve -pack path: %w", err)
	}
	data, err := os.ReadFile(packPath)
	if err != nil {
		return nil, fmt.Errorf("read -pack %s: %w", packPath, err)
	}
	run.targetPack = packPath
	run.targetBytes = data

	fixturesPath := strings.TrimSpace(opts.FixturesPath)
	if fixturesPath == "" {
		fixturesPath = discoverCompanionFixtures(packPath)
	}
	if fixturesPath == "" {
		return nil, fmt.Errorf("-pack %s has no companion fixtures; pass -fixtures or place <pack>.fixtures.yaml beside the pack", packPath)
	}
	fixtureCorpus, fixtureRoot, err := loadCompanionFixtures(fixturesPath, packPath)
	if err != nil {
		return nil, err
	}
	run.root = fixtureRoot
	run.corpus = fixtureCorpus
	if len(run.invalidPacks) == 0 {
		bundledRoot, bundledErr := bundledCorrelationDSLDir(opts.RepoRoot)
		if bundledErr == nil {
			if bundled, readErr := readCorrelationDSLCorpus(filepath.Join(bundledRoot, "corpus.yaml")); readErr == nil {
				run.invalidPacks = append([]string(nil), bundled.InvalidPacks...)
				if run.root != bundledRoot {
					for i, rel := range run.invalidPacks {
						run.invalidPacks[i] = filepath.Join(bundledRoot, rel)
					}
				}
			}
		}
	}
	return run, nil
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
		data, err := os.ReadFile(path)
		if err != nil {
			return pack.Pack{}, nil, fmt.Errorf("read pack %s: %w", path, err)
		}
		return cached, data, nil
	}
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
