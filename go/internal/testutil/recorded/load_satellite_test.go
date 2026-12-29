// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recorded

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	contentpolicy "github.com/eshu-hq/eshu/go/internal/content/policy"
)

type liveFileCase struct {
	pkg          string
	fixturePath  string
	wantLanguage string
	// On-disk source (when sourceDir != "") OR inline source (when inlineName != "").
	sourceDir    string
	sourceFile   string
	inlineName   string
	inlineSource string
}

type liveTreeCase struct {
	pkg          string
	fixturePath  string
	sourceDir    string
	requiredExts []string
	inlineFiles  map[string]string
}

func recordedLiveCases() ([]liveFileCase, []liveTreeCase) {
	files := []liveFileCase{
		{
			pkg:          "internal/testutil/recorded",
			fixturePath:  "testdata/sample.recorded.json",
			wantLanguage: "go",
			sourceDir:    "testdata",
			sourceFile:   "sample.go",
		},
		{
			pkg:          "internal/relationships",
			fixturePath:  "../../relationships/testdata/recorded/ansible_jenkins_jenkinsfile.fixture.json",
			wantLanguage: "groovy",
			sourceDir:    "../../../../tests/fixtures/ecosystems/ansible_jenkins_automation",
			sourceFile:   "Jenkinsfile",
		},
		{
			pkg:          "tools/internal/accuracygate",
			fixturePath:  "../../../tools/internal/accuracygate/testdata/recorded/complexity_go_branchy.fixture.json",
			wantLanguage: "go",
			inlineName:   "branchy.go",
			inlineSource: "package p\n\nfunc Branchy(x int) int {\n\tif x > 0 && x < 10 {\n\t\treturn 1\n\t}\n\tfor range []int{} {\n\t}\n\tswitch x {\n\tcase 1:\n\t\treturn 2\n\t}\n\treturn 0\n}\n",
		},
		{
			pkg:          "internal/content",
			fixturePath:  "../../content/testdata/recorded/lib_common_package_json.fixture.json",
			wantLanguage: "json",
			sourceDir:    "../../../../tests/fixtures/ecosystems/lib-common",
			sourceFile:   "package.json",
		},
		{
			pkg:          "internal/reducer/manifestdep",
			fixturePath:  "../../reducer/manifestdep/testdata/recorded/manifest_owner_npm_sdk.fixture.json",
			wantLanguage: "json",
			inlineName:   "package.json",
			inlineSource: `{"name": "@acme/shared-sdk", "version": "1.0.0"}`,
		},
		{
			pkg:          "internal/reducer/packages/correlation",
			fixturePath:  "../../reducer/packages/correlation/testdata/recorded/gomod_require.fixture.json",
			wantLanguage: "gomod",
			inlineName:   "go.mod",
			inlineSource: "module example.com/app\n\ngo 1.22\n\nrequire (\n\tgolang.org/x/text v0.3.7\n\tgolang.org/x/sys v0.10.0 // indirect\n)\n",
		},
		{
			pkg:          "internal/reducer/correlation",
			fixturePath:  "../../reducer/testdata/recorded/env_compare_application_prod.fixture.json",
			wantLanguage: "yaml",
			sourceDir:    "../../../../tests/fixtures/ecosystems/deployable-config",
			sourceFile:   "application.yaml",
		},
	}

	trees := []liveTreeCase{
		{
			pkg:          "internal/correlation/parity",
			fixturePath:  "../../correlation/parity/testdata/recorded/tiers_java.tree.fixture.json",
			sourceDir:    "../../../../tests/fixtures/sample_projects/sample_project_java",
			requiredExts: []string{".java"},
		},
		{
			pkg:         "internal/reducer/codeintel",
			fixturePath: "../../reducer/codeintel/testdata/recorded/ruby_absolute_reference.tree.fixture.json",
			inlineFiles: map[string]string{
				"app/controllers/admin/orders_controller.rb": "module Admin\n  class OrdersController < ::Base\n    def index\n      true\n    end\n  end\nend\n",
				"app/controllers/admin/base.rb":              "module Admin\n  class Base < ActiveRecord::Base\n  end\nend\n",
			},
		},
	}

	return files, trees
}

// TestRecordedSampleFixturesMatchLiveSatellite verifies at least one
// representative fixture from every consuming package of internal/testutil/recorded
// (all 9 packages across FileFixture and TreeFixture formats). Hermetically
// (always run, zero t.Skip), it enforces source_sha256, satellite_version,
// content_policy_digest, payload_sha256, mutated-source rejection, and complete
// package-table coverage. When ESHU_COLLECTOR_GIT_SATELLITE_BINARY is set
// (wired in CI e2e-tests.yml), it additionally runs `<binary> version --json`,
// `<binary> record -file`, and `<binary> record -tree` across all 9 packages
// and asserts payload equivalence (reflect.DeepEqual) plus full tree fact
// envelope equivalence (collector_kind, fact_kind, stable_fact_key,
// source_uri, source_confidence) against each committed fixture. Tree
// fixtures are not claimed to be raw-byte equal to live satellite output.
func TestRecordedSampleFixturesMatchLiveSatellite(t *testing.T) {
	t.Parallel()

	fileCases, treeCases := recordedLiveCases()
	assertAllConsumingPackagesCovered(t, fileCases, treeCases)

	// Hermetic verification of every consuming package's representative fixture.
	committedFiles := make([]FileFixture, len(fileCases))
	for i, tc := range fileCases {
		if tc.sourceDir != "" {
			committedFiles[i] = LoadFileFromSource(t, tc.fixturePath, filepath.Join(tc.sourceDir, tc.sourceFile))
		} else {
			committedFiles[i] = LoadFile(t, tc.fixturePath, []byte(tc.inlineSource))
		}
		if committedFiles[i].Language != tc.wantLanguage {
			t.Fatalf("%s (%s): committed Language = %q, want %q", tc.pkg, tc.fixturePath, committedFiles[i].Language, tc.wantLanguage)
		}
	}

	srcBytes, err := os.ReadFile("testdata/sample.go")
	if err != nil {
		t.Fatalf("read testdata/sample.go: %v", err)
	}
	if _, err := loadFile("testdata/sample.recorded.json", append(srcBytes, []byte("\n// mutated\n")...)); err == nil {
		t.Fatal("committed sample fixture accepted mutated source")
	}

	committedTrees := make([]TreeFixture, len(treeCases))
	for i, tc := range treeCases {
		if tc.sourceDir != "" {
			committedTrees[i] = LoadTreeFromDir(t, tc.fixturePath, tc.sourceDir, tc.requiredExts, "{{REPO_ROOT}}")
		} else {
			committedTrees[i] = LoadTree(t, tc.fixturePath, tc.inlineFiles, "{{REPO_ROOT}}")
		}
		if len(committedTrees[i].Scope.Facts) == 0 {
			t.Fatalf("%s (%s): committed tree fixture contains zero facts", tc.pkg, tc.fixturePath)
		}
	}

	binary := strings.TrimSpace(os.Getenv("ESHU_COLLECTOR_GIT_SATELLITE_BINARY"))
	if binary == "" {
		return
	}
	cleanBin := filepath.Clean(binary)

	verifyLiveSatelliteVersion(t, cleanBin, committedFiles[0].SatelliteVersion)
	for i, tc := range fileCases {
		t.Run("file/"+tc.pkg, func(t *testing.T) {
			t.Parallel()
			verifyLiveFileCase(t, cleanBin, tc, committedFiles[i])
		})
	}
	for i, tc := range treeCases {
		t.Run("tree/"+tc.pkg, func(t *testing.T) {
			t.Parallel()
			verifyLiveTreeCase(t, cleanBin, tc, committedTrees[i])
		})
	}
}

// assertAllConsumingPackagesCovered fails if any package under go/ (both the
// internal/ tree and the nested tools/ module) imports
// internal/testutil/recorded without a representative case in
// recordedLiveCases.
func assertAllConsumingPackagesCovered(t *testing.T, fileCases []liveFileCase, treeCases []liveTreeCase) {
	t.Helper()

	covered := make(map[string]struct{}, len(fileCases)+len(treeCases))
	for _, tc := range fileCases {
		covered[tc.pkg] = struct{}{}
	}
	for _, tc := range treeCases {
		covered[tc.pkg] = struct{}{}
	}
	if len(covered) < 9 {
		t.Fatalf("covered %d consuming packages, want at least 9: %v", len(covered), covered)
	}

	const importLine = `"github.com/eshu-hq/eshu/go/internal/testutil/recorded"`
	goFS := os.DirFS("../../..")
	consumers := map[string]struct{}{"internal/testutil/recorded": {}}
	err := fs.WalkDir(goFS, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "vendor" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		body, err := fs.ReadFile(goFS, rel)
		if err != nil {
			return err
		}
		if strings.Contains(string(body), importLine) {
			pkgDir := filepath.ToSlash(filepath.Dir(rel))
			consumers[pkgDir] = struct{}{}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk go packages: %v", err)
	}

	var missing []string
	for pkg := range consumers {
		if _, ok := covered[pkg]; !ok {
			missing = append(missing, pkg)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("packages importing internal/testutil/recorded missing from live satellite equivalence table: %v", missing)
	}
}

func verifyLiveSatelliteVersion(t *testing.T, cleanBin, wantVersion string) {
	t.Helper()

	verOut, err := exec.Command(cleanBin, "version", "--json").CombinedOutput() // #nosec G204 -- test invokes caller-configured satellite binary path
	if err != nil {
		t.Fatalf("satellite version --json failed: %v\n%s", err, verOut)
	}
	var verInfo struct {
		Version             string `json:"version"`
		ContentPolicyDigest string `json:"content_policy_digest"`
	}
	if err := json.Unmarshal(verOut, &verInfo); err != nil {
		t.Fatalf("unmarshal satellite version --json: %v", err)
	}
	if verInfo.ContentPolicyDigest != contentpolicy.DefaultContentStorePathPatternDigest {
		t.Fatalf("live satellite content_policy_digest = %q, want %q",
			verInfo.ContentPolicyDigest, contentpolicy.DefaultContentStorePathPatternDigest)
	}
	if verInfo.Version != wantVersion {
		t.Fatalf("live satellite version = %q, want committed %q", verInfo.Version, wantVersion)
	}
}

func verifyLiveFileCase(t *testing.T, cleanBin string, tc liveFileCase, committed FileFixture) {
	t.Helper()

	var absRoot, absSource string
	if tc.sourceDir != "" {
		var err error
		absRoot, err = filepath.Abs(tc.sourceDir)
		if err != nil {
			t.Fatalf("filepath.Abs(%q): %v", tc.sourceDir, err)
		}
		absSource = filepath.Join(absRoot, tc.sourceFile)
	} else {
		absRoot = t.TempDir()
		absSource = filepath.Join(absRoot, tc.inlineName)
		if err := os.WriteFile(absSource, []byte(tc.inlineSource), 0o600); err != nil {
			t.Fatalf("write inline source %q: %v", tc.inlineName, err)
		}
	}

	liveFixture := filepath.Join(t.TempDir(), "live.fixture.json")
	cmd := exec.Command(cleanBin, "record", "-file", absSource, "-repo-root", absRoot, "-out", liveFixture) // #nosec G204 -- test invokes caller-configured satellite binary path
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("satellite record -file %q failed: %v\n%s", absSource, err, out)
	}
	raw, err := os.ReadFile(liveFixture) // #nosec G304 -- reading temp file written by test above
	if err != nil {
		t.Fatalf("read live fixture: %v", err)
	}
	var live FileFixture
	if err := json.Unmarshal(raw, &live); err != nil {
		t.Fatalf("unmarshal live fixture: %v", err)
	}
	if live.SourceSHA256 != committed.SourceSHA256 {
		t.Fatalf("live record -file %s source_sha256 = %q, want %q", tc.pkg, live.SourceSHA256, committed.SourceSHA256)
	}
	if live.Language != committed.Language {
		t.Fatalf("live record -file %s language = %q, want %q", tc.pkg, live.Language, committed.Language)
	}
	livePayload := normalizeForLiveCompare(live.Payload, absRoot)
	wantPayload := normalizeForLiveCompare(committed.Payload, absRoot)
	if !reflect.DeepEqual(livePayload, wantPayload) {
		t.Fatalf("live satellite record -file %s diverged from committed %q:\ngot:  %#v\nwant: %#v",
			tc.pkg, tc.fixturePath, livePayload, wantPayload)
	}
}

// TestLiveTreeFactEnvelopeMismatch exercises the live fact-envelope
// comparison used by verifyLiveTreeCase (#13502): the full emitted fact
// envelope (collector_kind, fact_kind, stable_fact_key, source_uri,
// source_confidence) must match, with source_uri compared after
// normalizeForLiveCompare root substitution like payloads.
func TestLiveTreeFactEnvelopeMismatch(t *testing.T) {
	t.Parallel()

	const absTree = "/abs/tree"
	base := TreeFact{
		CollectorKind:    "git",
		FactKind:         "file",
		StableFactKey:    "file:repository:r_fixture00:a.py",
		SourceURI:        "{{REPO_ROOT}}/a.py",
		SourceConfidence: "observed",
		Payload:          map[string]any{"relative_path": "a.py"},
	}

	t.Run("matching envelope with normalized source_uri", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/a.py"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); !ok {
			t.Fatalf("liveTreeFactEnvelopeMismatch = field %q mismatch, want match", field)
		}
	})

	t.Run("mismatched source_confidence", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/a.py"
		got.SourceConfidence = "derived"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); ok || field != "source_confidence" {
			t.Fatalf("liveTreeFactEnvelopeMismatch = (%q, %v), want source_confidence mismatch", field, ok)
		}
	})

	t.Run("mismatched stable_fact_key", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/a.py"
		got.StableFactKey = "file:repository:r_fixture00:b.py"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); ok || field != "stable_fact_key" {
			t.Fatalf("liveTreeFactEnvelopeMismatch = (%q, %v), want stable_fact_key mismatch", field, ok)
		}
	})

	t.Run("mismatched source_uri after normalization", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/b.py"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); ok || field != "source_uri" {
			t.Fatalf("liveTreeFactEnvelopeMismatch = (%q, %v), want source_uri mismatch", field, ok)
		}
	})
}

func verifyLiveTreeCase(t *testing.T, cleanBin string, tc liveTreeCase, committed TreeFixture) {
	t.Helper()

	var absTree string
	if tc.sourceDir != "" {
		var err error
		absTree, err = filepath.Abs(tc.sourceDir)
		if err != nil {
			t.Fatalf("filepath.Abs(%q): %v", tc.sourceDir, err)
		}
	} else {
		absTree = t.TempDir()
		for rel, body := range tc.inlineFiles {
			full := filepath.Join(absTree, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("mkdir %q: %v", full, err)
			}
			if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
				t.Fatalf("write %q: %v", full, err)
			}
		}
	}

	liveFixture := filepath.Join(t.TempDir(), "live.tree.json")
	cmd := exec.Command( // #nosec G204 -- test invokes caller-configured satellite binary path
		cleanBin, "record",
		"-tree", absTree,
		"-repo-id", committed.Scope.RepoID,
		"-scope-id", committed.Scope.ScopeID,
		"-repo-root", absTree,
		"-out", liveFixture,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("satellite record -tree %q failed: %v\n%s", absTree, err, out)
	}
	raw, err := os.ReadFile(liveFixture) // #nosec G304 -- reading temp file written by test above
	if err != nil {
		t.Fatalf("read live tree fixture: %v", err)
	}
	var live TreeFixture
	if err := json.Unmarshal(raw, &live); err != nil {
		t.Fatalf("unmarshal live tree fixture: %v", err)
	}
	if live.SourceSHA256 != committed.SourceSHA256 {
		t.Fatalf("live record -tree %s source_sha256 = %q, want %q", tc.pkg, live.SourceSHA256, committed.SourceSHA256)
	}
	if len(live.Scope.Facts) != len(committed.Scope.Facts) {
		t.Fatalf("live record -tree %s fact count = %d, want %d", tc.pkg, len(live.Scope.Facts), len(committed.Scope.Facts))
	}
	for i := range committed.Scope.Facts {
		if field, ok := liveTreeFactEnvelopeMismatch(live.Scope.Facts[i], committed.Scope.Facts[i], absTree); !ok {
			t.Fatalf("live record -tree %s fact[%d] %s diverged from committed %q:\ngot:  %#v\nwant: %#v",
				tc.pkg, i, field, tc.fixturePath, live.Scope.Facts[i], committed.Scope.Facts[i])
		}
		gotFact := normalizeForLiveCompare(live.Scope.Facts[i].Payload, absTree)
		wantFact := normalizeForLiveCompare(committed.Scope.Facts[i].Payload, absTree)
		if !reflect.DeepEqual(gotFact, wantFact) {
			t.Fatalf("live record -tree %s fact[%d] payload diverged from committed %q:\ngot:  %#v\nwant: %#v",
				tc.pkg, i, tc.fixturePath, gotFact, wantFact)
		}
	}
}

// liveTreeFactEnvelopeMismatch reports the first diverging fact envelope
// field between a live satellite-emitted fact and its committed fixture
// counterpart (#13502). Envelope fields compare exactly, except source_uri
// which compares through normalizeForLiveCompare root substitution exactly
// like payloads. It returns the diverging wire field name and false on
// mismatch, or ("", true) when the envelopes match. Payload comparison
// stays with the caller.
func liveTreeFactEnvelopeMismatch(got, want TreeFact, absTree string) (string, bool) {
	switch {
	case got.CollectorKind != want.CollectorKind:
		return "collector_kind", false
	case got.FactKind != want.FactKind:
		return "fact_kind", false
	case got.StableFactKey != want.StableFactKey:
		return "stable_fact_key", false
	case got.SourceConfidence != want.SourceConfidence:
		return "source_confidence", false
	}
	gotURI := normalizeForLiveCompare(got.SourceURI, absTree)
	wantURI := normalizeForLiveCompare(want.SourceURI, absTree)
	if gotURI != wantURI {
		return "source_uri", false
	}
	return "", true
}

func normalizeForLiveCompare(v any, root string) any {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	var walk func(any) any
	walk = func(node any) any {
		switch typed := node.(type) {
		case string:
			s := strings.ReplaceAll(typed, realRoot, repoRootPlaceholder)
			return strings.ReplaceAll(s, root, repoRootPlaceholder)
		case map[string]any:
			out := make(map[string]any, len(typed))
			for k, val := range typed {
				out[k] = walk(val)
			}
			// fingerprint_stats.micros_total is wall-clock parse timing and varies per run.
			if stats, ok := out["fingerprint_stats"].(map[string]any); ok {
				stats["micros_total"] = float64(0)
			}
			return out
		case []any:
			out := make([]any, len(typed))
			for i, val := range typed {
				out[i] = walk(val)
			}
			return out
		default:
			return node
		}
	}
	return walk(v)
}
