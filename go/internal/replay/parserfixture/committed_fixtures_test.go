// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserfixture_test

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/replay"
	"github.com/eshu-hq/eshu/go/internal/replay/parserfixture"
	"github.com/eshu-hq/eshu/go/internal/replaycoverage"
	"gopkg.in/yaml.v3"
)

// updateFixtures regenerates the committed parser fixtures from the live parser.
// Run `go test ./internal/replay/parserfixture/ -update-fixtures` after a
// deliberate parser change, then review the fixture diff. Without it the golden
// assertion fails on any drift, which is the point: a parser change that drops or
// mis-attributes a fact (or its provenance) shows up as a fixture diff in CI.
var updateFixtures = flag.Bool("update-fixtures", false, "regenerate the committed parser fixtures from the live parser")

// fixtureCase is one committed parser fixture plus the package-local,
// parser-focused source tree and committed fixture that exercise it.
type fixtureCase struct {
	// parser is the coverage key suffix the manifest maps as parser:<parser>.
	parser string
	// treeDir is the package-local source tree under testdata/trees/<treeDir>.
	treeDir string
	// language is the parser language label every recorded fact must carry, proving
	// the intended parser — not a sibling — produced the fixture.
	language string
	// signatureArray is a parsed_file_data array that must be non-empty in at least
	// one fact, proving the parser's domain extraction ran (not just a bare file
	// fact). It distinguishes, e.g., a CloudFormation template from a plain YAML.
	signatureArray string
}

// ledgerCases enumerates the four parser-backing-ledger parsers. Keep this in
// lockstep with specs/parser-backing-ledger.v1.yaml: TestLedgerCasesMatchSpec
// fails if the spec adds or removes a parser without a fixture here.
func ledgerCases() []fixtureCase {
	return []fixtureCase{
		{parser: "cloudformation", treeDir: "cloudformation", language: "yaml", signatureArray: "cloudformation_resources"},
		{parser: "dockerfile", treeDir: "dockerfile", language: "dockerfile", signatureArray: "dockerfile_stages"},
		{parser: "hcl", treeDir: "hcl", language: "hcl", signatureArray: "terraform_resources"},
		{parser: "yaml", treeDir: "yaml", language: "yaml", signatureArray: "k8s_resources"},
	}
}

// languageFixtureCases enumerates C-12 (#4365) language-ledger parser fixtures
// that are visibility-only on the language scoreboard. They must not be added to
// specs/parser-backing-ledger.v1.yaml unless they become parser-backing ledger
// surfaces.
func languageFixtureCases() []fixtureCase {
	return []fixtureCase{
		{parser: "json", treeDir: "json", language: "json", signatureArray: "variables"},
		{parser: "sql", treeDir: "sql", language: "sql", signatureArray: "sql_tables"},
		{parser: "c", treeDir: "c", language: "c", signatureArray: "functions"},
		{parser: "cpp", treeDir: "cpp", language: "cpp", signatureArray: "functions"},
		{parser: "crossplane", treeDir: "crossplane", language: "yaml", signatureArray: "crossplane_xrds"},
		{parser: "csharp", treeDir: "csharp", language: "c_sharp", signatureArray: "functions"},
		{parser: "dart", treeDir: "dart", language: "dart", signatureArray: "functions"},
		{parser: "elixir", treeDir: "elixir", language: "elixir", signatureArray: "functions"},
		{parser: "haskell", treeDir: "haskell", language: "haskell", signatureArray: "functions"},
		{parser: "java", treeDir: "java", language: "java", signatureArray: "functions"},
		{parser: "javascript", treeDir: "javascript", language: "javascript", signatureArray: "functions"},
		{parser: "kotlin", treeDir: "kotlin", language: "kotlin", signatureArray: "functions"},
		{parser: "perl", treeDir: "perl", language: "perl", signatureArray: "functions"},
		{parser: "php", treeDir: "php", language: "php", signatureArray: "functions"},
		{parser: "ruby", treeDir: "ruby", language: "ruby", signatureArray: "functions"},
		{parser: "rust", treeDir: "rust", language: "rust", signatureArray: "functions"},
		{parser: "scala", treeDir: "scala", language: "scala", signatureArray: "functions"},
		{parser: "swift", treeDir: "swift", language: "swift", signatureArray: "functions"},
		{parser: "typescript", treeDir: "typescript", language: "typescript", signatureArray: "functions"},
		{parser: "typescriptjsx", treeDir: "typescriptjsx", language: "tsx", signatureArray: "functions"},
	}
}

func committedFixtureCases() []fixtureCase {
	cases := append([]fixtureCase{}, ledgerCases()...)
	cases = append(cases, languageFixtureCases()...)
	return cases
}

// packageDir is the directory holding this test file (the parserfixture package).
func packageDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	return filepath.Dir(file)
}

// repoRoot resolves the repository root four levels above the package directory
// (parserfixture -> replay -> internal -> go -> repo root). It is the root the
// committed fixtures are portable against.
func repoRoot(t *testing.T) string {
	t.Helper()
	return filepath.Clean(filepath.Join(packageDir(t), "..", "..", "..", ".."))
}

func (tc fixtureCase) treePath(t *testing.T) string {
	return filepath.Join(packageDir(t), "testdata", "trees", tc.treeDir)
}

func (tc fixtureCase) fixturePath(t *testing.T) string {
	return filepath.Join(packageDir(t), "testdata", "fixtures", tc.parser+".fixture.json")
}

// newLiveEmitter builds an emitter backed by the pinned git satellite binary.
func (tc fixtureCase) newLiveEmitter(t *testing.T, satelliteBinary string) *parserfixture.Emitter {
	t.Helper()
	em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
		ScopeID:         "parser_fixture:" + tc.parser,
		RepoID:          tc.parser,
		TreePath:        tc.treePath(t),
		SatelliteBinary: satelliteBinary,
	})
	if err != nil {
		t.Fatalf("%s: NewEmitter: %v", tc.parser, err)
	}
	return em
}

// TestCommittedParserFixturesAreCurrent is the committed parser-fixture gate:
//   - When ESHU_COLLECTOR_GIT_SATELLITE_BINARY is set (enforced in CI by
//     .github/workflows/e2e-tests.yml) or -update-fixtures is passed, it runs
//     the live pinned satellite over every C-3 and C-12 tree and asserts
//     byte-for-byte canonical parity with the committed fixture.
//   - When running offline in unit CI without the satellite binary, it
//     validates non-tautological structural, canonical, portability, and
//     source-tree correspondence directly against testdata/trees/<treeDir>
//     (every recorded relative_path resolves to a real source file on disk,
//     the committed JSON is canonical and portable with zero host paths, and
//     rehydrated Source replay is deterministic across poll cycles).
func TestCommittedParserFixturesAreCurrent(t *testing.T) {
	root := repoRoot(t)
	liveBinary := strings.TrimSpace(os.Getenv(gitsatellite.BinaryEnv))

	for _, tc := range committedFixtureCases() {
		t.Run(tc.parser, func(t *testing.T) {
			fixturePath := tc.fixturePath(t)

			if liveBinary != "" || *updateFixtures {
				tmp := filepath.Join(t.TempDir(), tc.parser+".json")
				if err := parserfixture.Record(context.Background(), parserfixture.RecordOptions{
					Emitter:  tc.newLiveEmitter(t, liveBinary),
					Path:     tmp,
					RepoRoot: root,
				}); err != nil {
					t.Fatalf("Record: %v", err)
				}
				fresh, err := os.ReadFile(tmp)
				if err != nil {
					t.Fatalf("read fresh recording: %v", err)
				}
				if *updateFixtures {
					if err := os.MkdirAll(filepath.Dir(fixturePath), 0o755); err != nil {
						t.Fatalf("mkdir fixtures: %v", err)
					}
					// #nosec G306 -- committed, world-readable test fixture, not a secret.
					if err := os.WriteFile(fixturePath, fresh, 0o644); err != nil {
						t.Fatalf("write fixture: %v", err)
					}
					t.Logf("updated %s", fixturePath)
					return
				}
				committed, err := os.ReadFile(fixturePath)
				if err != nil {
					t.Fatalf("read committed fixture %q (run with -update-fixtures to create it): %v", fixturePath, err)
				}
				if string(committed) != string(fresh) {
					t.Errorf("committed fixture %q is stale; re-run with -update-fixtures and review the diff", fixturePath)
				}
				if filepath.IsAbs(root) && bytes.Contains(committed, []byte(root)) {
					t.Errorf("committed fixture %q leaks an absolute checkout path", fixturePath)
				}
				return
			}

			// Offline unit CI path: live satellite re-parse currency is enforced in
			// .github/workflows/e2e-tests.yml when ESHU_COLLECTOR_GIT_SATELLITE_BINARY
			// is configured. Here we verify structural validity, canonical form,
			// portability, and direct correspondence to testdata/trees/<treeDir>.
			committed, err := os.ReadFile(fixturePath)
			if err != nil {
				t.Fatalf("read committed fixture %q: %v", fixturePath, err)
			}
			if filepath.IsAbs(root) && bytes.Contains(committed, []byte(root)) {
				t.Errorf("committed fixture %q leaks an absolute checkout path", fixturePath)
			}
			if !bytes.Contains(committed, []byte("{{REPO_ROOT}}")) {
				t.Errorf("committed fixture %q is missing {{REPO_ROOT}} portability sentinel", fixturePath)
			}
			if _, err := parserfixture.ParseAndValidate(committed); err != nil {
				t.Fatalf("ParseAndValidate(%q): %v", fixturePath, err)
			}
			canonicalized, err := replay.Canonicalize(committed, replay.DefaultCanonicalOptions())
			if err != nil {
				t.Fatalf("Canonicalize(%q): %v", fixturePath, err)
			}
			if !bytes.Equal(committed, canonicalized) {
				t.Errorf("committed fixture %q is not in canonical form", fixturePath)
			}

			rehydrated, err := parserfixture.LoadFileRehydrated(fixturePath, root)
			if err != nil {
				t.Fatalf("LoadFileRehydrated(%q): %v", fixturePath, err)
			}
			wantScopeID := "parser_fixture:" + tc.parser
			if rehydrated.Scope.ScopeID != wantScopeID {
				t.Errorf("scope_id = %q, want %q", rehydrated.Scope.ScopeID, wantScopeID)
			}
			if rehydrated.Scope.RepoID != tc.parser {
				t.Errorf("repo_id = %q, want %q", rehydrated.Scope.RepoID, tc.parser)
			}
			if wantGen := replay.DerivedGenerationID(wantScopeID); rehydrated.Scope.GenerationID != wantGen {
				t.Errorf("generation_id = %q, want %q", rehydrated.Scope.GenerationID, wantGen)
			}

			treeDir := tc.treePath(t)
			for i, fct := range rehydrated.Scope.Facts {
				relPath, _ := fct.Payload["relative_path"].(string)
				if strings.TrimSpace(relPath) == "" {
					t.Errorf("fact[%d] (%q) missing payload.relative_path", i, fct.StableFactKey)
					continue
				}
				expectedAbs := filepath.Join(treeDir, filepath.FromSlash(relPath))
				info, statErr := os.Stat(expectedAbs)
				if statErr != nil || info.IsDir() {
					t.Errorf("fact[%d] (%q) relative_path %q does not resolve to a regular file in %q: err=%v", i, fct.StableFactKey, relPath, treeDir, statErr)
				}
				if fct.SourceURI != expectedAbs {
					t.Errorf("fact[%d] (%q) source_uri = %q, want %q", i, fct.StableFactKey, fct.SourceURI, expectedAbs)
				}
			}

			src, err := parserfixture.NewSourceRehydrated(fixturePath, root)
			if err != nil {
				t.Fatalf("NewSourceRehydrated(%q): %v", fixturePath, err)
			}
			firstPass := drainEnvelopes(t, src)
			secondPass := drainEnvelopes(t, src)
			if len(firstPass) == 0 || len(firstPass) != len(secondPass) {
				t.Fatalf("Source replay count mismatch across poll cycles: first=%d second=%d", len(firstPass), len(secondPass))
			}
			for i := range firstPass {
				assertEnvelopeEqual(t, firstPass[i], secondPass[i])
			}
		})
	}
}

// TestCommittedParserFixturesReplayGreenWithProvenance is the R-7 replay proof:
// loading each committed fixture (rehydrated to the local checkout) and
// replaying it yields envelopes carrying full SourceRef provenance resolving to
// real files under testdata/trees/, the intended parser's language, and a
// non-empty domain signature. When ESHU_COLLECTOR_GIT_SATELLITE_BINARY is set,
// it also asserts exact parity against live satellite emission.
func TestCommittedParserFixturesReplayGreenWithProvenance(t *testing.T) {
	root := repoRoot(t)
	liveBinary := strings.TrimSpace(os.Getenv(gitsatellite.BinaryEnv))

	for _, tc := range committedFixtureCases() {
		t.Run(tc.parser, func(t *testing.T) {
			src, err := parserfixture.NewSourceRehydrated(tc.fixturePath(t), root)
			if err != nil {
				t.Fatalf("NewSourceRehydrated: %v", err)
			}
			replayed := drainEnvelopes(t, src)
			if len(replayed) == 0 {
				t.Fatalf("%s: replayed source produced no envelopes", tc.parser)
			}

			if liveBinary != "" {
				live := drainEnvelopes(t, tc.newLiveEmitter(t, liveBinary))
				if len(replayed) != len(live) {
					t.Fatalf("%s: envelope count drift: live=%d replayed=%d", tc.parser, len(live), len(replayed))
				}
				for i := range live {
					assertEnvelopeEqual(t, live[i], replayed[i])
				}
			}

			sawSignature := false
			for i := range replayed {
				// Provenance must be present, absolute (rehydrated to this checkout),
				// and resolve to a real source file under the case's tree.
				if replayed[i].SourceRef.SourceURI == "" {
					t.Errorf("%s: fact %q lost SourceURI provenance", tc.parser, replayed[i].StableFactKey)
				} else if strings.Contains(replayed[i].SourceRef.SourceURI, "{{REPO_ROOT}}") {
					t.Errorf("%s: fact %q SourceURI leaked unbound sentinel %q", tc.parser, replayed[i].StableFactKey, replayed[i].SourceRef.SourceURI)
				} else if _, statErr := os.Stat(replayed[i].SourceRef.SourceURI); statErr != nil {
					t.Errorf("%s: fact %q SourceURI %q does not exist on disk: %v", tc.parser, replayed[i].StableFactKey, replayed[i].SourceRef.SourceURI, statErr)
				}
				if replayed[i].SourceRef.SourceSystem != "git" {
					t.Errorf("%s: fact %q source_system=%q want git", tc.parser, replayed[i].StableFactKey, replayed[i].SourceRef.SourceSystem)
				}
				if replayed[i].SourceRef.SourceRecordID != replayed[i].StableFactKey {
					t.Errorf("%s: fact %q source_record_id=%q want %q", tc.parser, replayed[i].StableFactKey, replayed[i].SourceRef.SourceRecordID, replayed[i].StableFactKey)
				}
				if strings.Contains(mustJSON(t, replayed[i].Payload), "{{REPO_ROOT}}") {
					t.Errorf("%s: fact %q payload leaked unbound {{REPO_ROOT}} sentinel", tc.parser, replayed[i].StableFactKey)
				}
				if pfd, ok := replayed[i].Payload["parsed_file_data"].(map[string]any); ok {
					if arr, ok := pfd[tc.signatureArray].([]any); ok && len(arr) > 0 {
						sawSignature = true
					}
				}
				if lang, _ := replayed[i].Payload["language"].(string); lang != tc.language {
					t.Errorf("%s: fact %q language=%q want %q", tc.parser, replayed[i].StableFactKey, lang, tc.language)
				}
			}
			if !sawSignature {
				t.Errorf("%s: no fact carries a non-empty %q; the fixture does not prove this parser's extraction", tc.parser, tc.signatureArray)
			}
		})
	}
}

// TestLedgerCasesMatchSpec keeps the C-3 fixtures in lockstep with the
// parser-backing ledger: if a parser is added to or removed from
// specs/parser-backing-ledger.v1.yaml without a corresponding fixture case here,
// this fails — so parser coverage cannot silently drop below 100% of the ledger.
func TestLedgerCasesMatchSpec(t *testing.T) {
	specPath := filepath.Join(repoRoot(t), "specs", "parser-backing-ledger.v1.yaml")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read ledger spec: %v", err)
	}
	var spec struct {
		Parsers []struct {
			Parser string `yaml:"parser"`
		} `yaml:"parser_backing"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse ledger spec: %v", err)
	}
	specSet := map[string]bool{}
	for _, p := range spec.Parsers {
		specSet[p.Parser] = true
	}
	caseSet := map[string]bool{}
	for _, tc := range ledgerCases() {
		caseSet[tc.parser] = true
	}
	for p := range specSet {
		if !caseSet[p] {
			t.Errorf("parser %q is in the ledger spec but has no committed-fixture case (C-3 must cover every ledger parser)", p)
		}
	}
	for p := range caseSet {
		if !specSet[p] {
			t.Errorf("fixture case %q is not in the ledger spec; remove it or fix the parser name", p)
		}
	}
}

func TestLanguageFixtureCasesMatchManifest(t *testing.T) {
	specsDir := filepath.Join(repoRoot(t), "specs")
	manifest, err := replaycoverage.LoadManifest(filepath.Join(specsDir, replaycoverage.ManifestFileName))
	if err != nil {
		t.Fatalf("LoadManifest(real): %v", err)
	}
	parserLedger, err := replaycoverage.LoadParserLedger(filepath.Join(specsDir, replaycoverage.ParserLedgerFileName))
	if err != nil {
		t.Fatalf("LoadParserLedger(real): %v", err)
	}
	languageLedger, err := replaycoverage.LoadLanguageLedger(filepath.Join(specsDir, replaycoverage.LanguageLedgerFileName))
	if err != nil {
		t.Fatalf("LoadLanguageLedger(real): %v", err)
	}

	manifestRefs := manifestLanguageFixtureRefs(t, manifest, parserLedger, languageLedger)
	caseRefs := languageFixtureCaseRefs(t, parserLedger, languageLedger)
	for parser, ref := range manifestRefs {
		if got, ok := caseRefs[parser]; !ok {
			t.Errorf("manifest language fixture %q ref %q has no parserfixture-tests languageFixtureCases entry", parser, ref)
		} else if got != ref {
			t.Errorf("language fixture %q ref mismatch: languageFixtureCases=%q manifest=%q", parser, got, ref)
		}
	}
	for parser, ref := range caseRefs {
		if got, ok := manifestRefs[parser]; !ok {
			t.Errorf("languageFixtureCases entry %q ref %q is missing from parserfixture-tests manifest coverage", parser, ref)
		} else if got != ref {
			t.Errorf("language fixture %q ref mismatch: manifest=%q languageFixtureCases=%q", parser, got, ref)
		}
	}
}

func manifestLanguageFixtureRefs(
	t *testing.T,
	manifest replaycoverage.Manifest,
	parserLedger replaycoverage.ParserLedger,
	languageLedger replaycoverage.LanguageLedger,
) map[string]string {
	t.Helper()
	parserBacked := map[string]struct{}{}
	for _, parser := range parserLedger.Parsers {
		parserBacked[parser.Parser] = struct{}{}
	}
	languageNames := map[string]struct{}{}
	for _, lang := range languageLedger.Languages {
		languageNames[lang.Language] = struct{}{}
	}
	refs := map[string]string{}
	for _, entry := range manifest.Coverage {
		if entry.Scenario != replaycoverage.ScenarioParserFixture ||
			entry.ScenarioType != replaycoverage.ScenarioTypeBaseline {
			continue
		}
		parser, ok := strings.CutPrefix(entry.Surface, replaycoverage.ParserSurfacePrefix)
		if !ok || parser == "" {
			t.Fatalf("parser fixture coverage entry has non-parser surface %q", entry.Surface)
		}
		if _, ok := parserBacked[parser]; ok {
			continue
		}
		if _, ok := languageNames[parser]; !ok {
			t.Fatalf("manifest parser fixture %q is not in the parser-backing ledger or language ledger", entry.Surface)
		}
		if entry.ProofGate != "parserfixture-tests" {
			t.Fatalf("manifest language fixture %q proof_gate=%q, want parserfixture-tests", entry.Surface, entry.ProofGate)
		}
		wantRef := parserFixtureRef(parser)
		if entry.Ref != wantRef {
			t.Fatalf("manifest language fixture %q ref=%q, want %q", entry.Surface, entry.Ref, wantRef)
		}
		refs[parser] = entry.Ref
	}
	return refs
}

func languageFixtureCaseRefs(
	t *testing.T,
	parserLedger replaycoverage.ParserLedger,
	languageLedger replaycoverage.LanguageLedger,
) map[string]string {
	t.Helper()
	parserBacked := map[string]struct{}{}
	for _, parser := range parserLedger.Parsers {
		parserBacked[parser.Parser] = struct{}{}
	}
	languageNames := map[string]struct{}{}
	for _, lang := range languageLedger.Languages {
		languageNames[lang.Language] = struct{}{}
	}
	refs := map[string]string{}
	root := repoRoot(t)
	for _, tc := range languageFixtureCases() {
		if _, ok := parserBacked[tc.parser]; ok {
			t.Fatalf("languageFixtureCases entry %q is parser-backing ledger coverage; keep it in ledgerCases", tc.parser)
		}
		if _, ok := languageNames[tc.parser]; !ok {
			t.Fatalf("languageFixtureCases entry %q is not in the language-feature parity ledger", tc.parser)
		}
		fixturePath, err := filepath.Rel(root, tc.fixturePath(t))
		if err != nil {
			t.Fatalf("%s: fixture path is not relative to repo root: %v", tc.parser, err)
		}
		ref := filepath.ToSlash(fixturePath)
		if ref != parserFixtureRef(tc.parser) {
			t.Fatalf("languageFixtureCases entry %q fixture path=%q, want %q", tc.parser, ref, parserFixtureRef(tc.parser))
		}
		if prev, dup := refs[tc.parser]; dup {
			t.Fatalf("duplicate languageFixtureCases entry %q: %q and %q", tc.parser, prev, ref)
		}
		refs[tc.parser] = ref
	}
	return refs
}

func parserFixtureRef(parser string) string {
	return "go/internal/replay/parserfixture/testdata/fixtures/" + parser + ".fixture.json"
}
