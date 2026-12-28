// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package resolutionparity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance"
	"github.com/eshu-hq/eshu/go/internal/facts"
	codecall "github.com/eshu-hq/eshu/go/internal/reducer/code/call"
	"github.com/eshu-hq/eshu/go/internal/testutil/recorded"
)

// entityBuckets are the parsed_file_data buckets whose items the reducer indexes
// by uid. The parser emits names and line spans but assigns uids downstream in
// the ingester, so the golden harness injects deterministic synthetic uids to
// stand in for content-entity identity.
var entityBuckets = []string{"functions", "classes", "structs", "interfaces", "type_aliases"}

func assignSyntheticUIDs(parsed map[string]any, relativePath string) {
	for _, bucket := range entityBuckets {
		switch typed := parsed[bucket].(type) {
		case []map[string]any:
			for i := range typed {
				ensureSyntheticUID(typed[i], bucket, relativePath)
			}
		case []any:
			for _, item := range typed {
				if asMap, ok := item.(map[string]any); ok {
					ensureSyntheticUID(asMap, bucket, relativePath)
				}
			}
		}
	}
}

func ensureSyntheticUID(item map[string]any, bucket string, relativePath string) {
	if existing, _ := item["uid"].(string); strings.TrimSpace(existing) != "" {
		return
	}
	name, _ := item["name"].(string)
	item["uid"] = fmt.Sprintf("ent:%s:%s:%s:%v", relativePath, bucket, name, item["line_number"])
}

// goldenPath is the checked-in per-language resolution-tier distribution.
const goldenPath = "testdata/resolution_tiers.golden.json"

type resolutionTierFixture struct {
	language string
	dir      string
	exts     []string
	smoke    *goldenCallGraphFixture
}

// sampleProjectLanguageFixtures pins richer sample-project corpora for
// languages where the repository already has enough files to observe tier
// distribution beyond a single exact-edge smoke fixture.
var sampleProjectLanguageFixtures = []resolutionTierFixture{
	{language: "go", dir: "sample_project_go", exts: []string{".go"}},
	{language: "python", dir: "sample_project", exts: []string{".py"}},
	{language: "typescript", dir: "sample_project_typescript", exts: []string{".ts", ".tsx"}},
	{language: "java", dir: "sample_project_java", exts: []string{".java"}},
}

func languageFixtures() []resolutionTierFixture {
	fixtures := append([]resolutionTierFixture(nil), sampleProjectLanguageFixtures...)
	covered := make(map[string]struct{}, len(fixtures))
	for _, fixture := range fixtures {
		covered[fixture.language] = struct{}{}
	}
	// Long-tail languages without richer sample-project corpora get explicit
	// same-file smoke snapshots from source-authored exact-edge fixtures. These
	// keep languages visible in the tier golden without claiming broad tier
	// distribution for import-binding, SCIP, or cross-repo behavior.
	for index := range sourceCallGraphFixtures {
		source := &sourceCallGraphFixtures[index]
		if _, ok := covered[source.language]; ok {
			continue
		}
		fixtures = append(fixtures, resolutionTierFixture{
			language: source.language,
			smoke:    source,
		})
		covered[source.language] = struct{}{}
	}
	sort.Slice(fixtures, func(i, j int) bool {
		return fixtures[i].language < fixtures[j].language
	})
	return fixtures
}

// tallyResolutionTiers loads the satellite-recorded tree fixture for one
// language corpus (verifying every file matching fixture.exts is recorded and
// its SHA-256 matches disk), runs the reducer's code-call extraction, and
// counts the resolution_method of each emitted row. A row that somehow lacks a
// method is tallied as unspecified so a dropped-method regression is visible.
func tallyResolutionTiers(t *testing.T, fixture resolutionTierFixture) map[string]int {
	t.Helper()

	if fixture.smoke != nil {
		return tallySourceResolutionTiers(t, *fixture.smoke)
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", "tests", "fixtures", "sample_projects", fixture.dir))
	if err != nil {
		t.Fatalf("filepath.Abs(%q) error = %v", fixture.dir, err)
	}
	fixturePath := filepath.Join("testdata", "recorded", "tiers_"+fixture.language+".tree.fixture.json")
	tree := recorded.LoadTreeFromDir(t, fixturePath, repoRoot, fixture.exts, repoRoot)

	envelopes := make([]facts.Envelope, 0, len(tree.Scope.Facts))
	for _, fact := range tree.Scope.Facts {
		if fact.FactKind != "file" {
			continue
		}
		relativePath, _ := fact.Payload["relative_path"].(string)
		if !hasMatchingExt(relativePath, fixture.exts) {
			continue
		}
		parsed, _ := recorded.NormalizeGoTypes(fact.Payload["parsed_file_data"]).(map[string]any)
		if parsed == nil {
			continue
		}
		assignSyntheticUIDs(parsed, relativePath)
		envelopes = append(envelopes, facts.Envelope{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          "resolutionparity-" + fixture.language,
				"relative_path":    relativePath,
				"parsed_file_data": parsed,
			},
		})
	}
	if len(envelopes) == 0 {
		t.Fatalf("fixture %q matched no files in %q", fixture.language, repoRoot)
	}

	_, rows := codecall.ExtractRows(envelopes)
	return tallyCodeCallRows(rows)
}

func hasMatchingExt(path string, exts []string) bool {
	ext := filepath.Ext(path)
	for _, want := range exts {
		if strings.EqualFold(ext, want) {
			return true
		}
	}
	return false
}

func tallySourceResolutionTiers(t *testing.T, fixture goldenCallGraphFixture) map[string]int {
	t.Helper()

	trimmedFiles := make(map[string]string, len(fixture.files))
	for relativePath, source := range fixture.files {
		trimmedFiles[filepath.ToSlash(relativePath)] = strings.TrimLeft(source, "\n")
	}
	fixturePath := filepath.Join("testdata", "recorded", "callgraph_"+fixture.language+".tree.fixture.json")
	tree := recorded.LoadTree(t, fixturePath, trimmedFiles, "/repo")

	repoID := "resolutionparity-tier-" + fixture.language
	envelopes := []facts.Envelope{{
		FactKind: "repository",
		Payload: map[string]any{
			"repo_id":     repoID,
			"imports_map": tree.ImportsMap,
		},
	}}
	uidByName := map[string]string{
		fixture.caller: "content-entity:" + fixture.language + ":" + fixture.caller,
		fixture.callee: "content-entity:" + fixture.language + ":" + fixture.callee,
	}
	for _, fact := range tree.Scope.Facts {
		if fact.FactKind != "file" {
			continue
		}
		relativePath, _ := fact.Payload["relative_path"].(string)
		relativePath = filepath.ToSlash(relativePath)
		parsed, _ := recorded.NormalizeGoTypes(fact.Payload["parsed_file_data"]).(map[string]any)
		assignGoldenCallGraphUIDs(parsed, uidByName, fixture.uidByPath, relativePath)
		envelopes = append(envelopes, facts.Envelope{
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":          repoID,
				"relative_path":    relativePath,
				"parsed_file_data": parsed,
			},
		})
	}

	_, rows := codecall.ExtractRows(envelopes)
	return tallyCodeCallRows(rows)
}

func tallyCodeCallRows(rows []map[string]any) map[string]int {
	tally := make(map[string]int)
	for _, row := range rows {
		method, _ := row["resolution_method"].(string)
		if strings.TrimSpace(method) == "" {
			method = codeprovenance.MethodUnspecified
		}
		tally[method]++
	}
	return tally
}

// TestResolutionTierGoldens is the per-language resolution parity gate. It runs
// in the normal CI matrix and fails when the resolution-tier distribution drifts
// from the checked-in golden. Set ESHU_UPDATE_RESOLUTION_GOLDENS=1 to rewrite
// the golden after an intended, explained tier change.
func TestResolutionTierGoldens(t *testing.T) {
	t.Parallel()

	fixtures := languageFixtures()
	got := make(map[string]map[string]int, len(fixtures))
	for _, fixture := range fixtures {
		tally := tallyResolutionTiers(t, fixture)
		// Every classified method emitted MUST be in the closed vocabulary.
		for method := range tally {
			if !codeprovenance.Valid(method) {
				t.Errorf("language %q emitted unknown resolution_method %q (not in ADR #2222 vocabulary)", fixture.language, method)
			}
		}
		got[fixture.language] = tally
	}

	if os.Getenv("ESHU_UPDATE_RESOLUTION_GOLDENS") == "1" {
		writeGolden(t, got)
		t.Log("updated resolution-tier golden")
		return
	}

	want := readGolden(t)
	for _, fixture := range fixtures {
		assertTallyEqual(t, fixture.language, want[fixture.language], got[fixture.language])
	}
}

func TestResolutionTierSmokeFixturesCoverSourceLanguages(t *testing.T) {
	t.Parallel()

	covered := map[string]struct{}{}
	for _, fixture := range languageFixtures() {
		covered[fixture.language] = struct{}{}
	}

	var missing []string
	for _, language := range callGraphSourceLanguages(t) {
		if _, ok := covered[language]; !ok {
			missing = append(missing, language)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("missing resolution-tier smoke fixture for source languages: %v", missing)
	}
}

func assertTallyEqual(t *testing.T, language string, want, got map[string]int) {
	t.Helper()
	if want == nil {
		t.Fatalf("golden missing language %q; regenerate with ESHU_UPDATE_RESOLUTION_GOLDENS=1", language)
	}
	keys := map[string]struct{}{}
	for k := range want {
		keys[k] = struct{}{}
	}
	for k := range got {
		keys[k] = struct{}{}
	}
	for method := range keys {
		if want[method] != got[method] {
			t.Errorf("language %q tier %q = %d, want %d (resolution regression; if intended, regenerate with ESHU_UPDATE_RESOLUTION_GOLDENS=1)",
				language, method, got[method], want[method])
		}
	}
}

func readGolden(t *testing.T) map[string]map[string]int {
	t.Helper()
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %q error = %v; regenerate with ESHU_UPDATE_RESOLUTION_GOLDENS=1", goldenPath, err)
	}
	var golden map[string]map[string]int
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("unmarshal golden error = %v", err)
	}
	return golden
}

func writeGolden(t *testing.T, golden map[string]map[string]int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
		t.Fatalf("mkdir testdata error = %v", err)
	}
	raw, err := json.MarshalIndent(golden, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden error = %v", err)
	}
	if err := os.WriteFile(goldenPath, append(raw, '\n'), 0o644); err != nil {
		t.Fatalf("write golden error = %v", err)
	}
}
