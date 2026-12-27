// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recorded

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contentpolicy"
)

// TestRecordedSampleFixturesMatchLiveSatellite always verifies committed
// fixtures (the package-local sample plus representative bulk FileFixture and
// TreeFixture records from migrated packages) through LoadFileFromSource and
// LoadTreeFromDir, enforcing source_sha256, satellite_version,
// content_policy_digest, and payload_sha256 hermetically. When
// ESHU_COLLECTOR_GIT_SATELLITE_BINARY is set (wired in CI e2e-tests.yml), it
// additionally proves `<binary> version --json`, `<binary> record -file`, and
// `<binary> record -tree` reproduce payloads reflect.DeepEqual to the committed
// fixtures across both single-file and tree formats.
func TestRecordedSampleFixturesMatchLiveSatellite(t *testing.T) {
	t.Parallel()

	const (
		samplePath          = "testdata/sample.go"
		committedSamplePath = "testdata/sample.recorded.json"
		bulkJenkinsSource   = "../../../../tests/fixtures/ecosystems/ansible_jenkins_automation/Jenkinsfile"
		bulkJenkinsFixture  = "../../relationships/testdata/recorded/ansible_jenkins_jenkinsfile.fixture.json"
		bulkJavaTreeDir     = "../../../../tests/fixtures/sample_projects/sample_project_java"
		bulkJavaTreeFixture = "../../resolutionparity/testdata/recorded/tiers_java.tree.fixture.json"
	)

	// Hermetic verification of sample + bulk FileFixture + bulk TreeFixture (zero t.Skip).
	committedSample := LoadFileFromSource(t, committedSamplePath, samplePath)
	if committedSample.Language != "go" {
		t.Fatalf("committed sample Language = %q, want go", committedSample.Language)
	}
	srcBytes, err := os.ReadFile("testdata/sample.go")
	if err != nil {
		t.Fatalf("read %q: %v", samplePath, err)
	}
	if _, err := loadFile(committedSamplePath, append(srcBytes, []byte("\n// mutated\n")...)); err == nil {
		t.Fatal("committed sample fixture accepted mutated source")
	}

	committedBulkFile := LoadFileFromSource(t, bulkJenkinsFixture, bulkJenkinsSource)
	if committedBulkFile.Language != "groovy" {
		t.Fatalf("committed bulk Jenkinsfile Language = %q, want groovy", committedBulkFile.Language)
	}
	committedBulkTree := LoadTreeFromDir(t, bulkJavaTreeFixture, bulkJavaTreeDir, []string{".java"}, "{{REPO_ROOT}}")
	if len(committedBulkTree.Scope.Facts) == 0 {
		t.Fatal("committed bulk Java tree fixture contains zero facts")
	}

	binary := strings.TrimSpace(os.Getenv("ESHU_COLLECTOR_GIT_SATELLITE_BINARY"))
	if binary == "" {
		return
	}
	cleanBin := filepath.Clean(binary)

	verifyLiveSatelliteVersion(t, cleanBin, committedSample.SatelliteVersion)
	verifyLiveFileEquivalence(t, cleanBin, "testdata", "sample.go", committedSample)
	verifyLiveFileEquivalence(t, cleanBin, "../../../../tests/fixtures/ecosystems/ansible_jenkins_automation", "Jenkinsfile", committedBulkFile)
	verifyLiveTreeEquivalence(t, cleanBin, bulkJavaTreeDir, committedBulkTree)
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

func verifyLiveFileEquivalence(t *testing.T, cleanBin, repoDirRel, fileName string, committed FileFixture) {
	t.Helper()

	absRoot, err := filepath.Abs(repoDirRel)
	if err != nil {
		t.Fatalf("filepath.Abs(%q): %v", repoDirRel, err)
	}
	absSource := filepath.Join(absRoot, fileName)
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
		t.Fatalf("live record -file %q source_sha256 = %q, want %q", fileName, live.SourceSHA256, committed.SourceSHA256)
	}
	if live.Language != committed.Language {
		t.Fatalf("live record -file %q language = %q, want %q", fileName, live.Language, committed.Language)
	}
	livePayload := normalizeForLiveCompare(live.Payload, absRoot)
	wantPayload := normalizeForLiveCompare(committed.Payload, absRoot)
	if !reflect.DeepEqual(livePayload, wantPayload) {
		t.Fatalf("live satellite record -file %q diverged from committed fixture:\ngot:  %#v\nwant: %#v",
			fileName, livePayload, wantPayload)
	}
}

func verifyLiveTreeEquivalence(t *testing.T, cleanBin, treeDirRel string, committed TreeFixture) {
	t.Helper()

	absTree, err := filepath.Abs(treeDirRel)
	if err != nil {
		t.Fatalf("filepath.Abs(%q): %v", treeDirRel, err)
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
		t.Fatalf("live record -tree %q source_sha256 = %q, want %q", treeDirRel, live.SourceSHA256, committed.SourceSHA256)
	}
	if len(live.Scope.Facts) != len(committed.Scope.Facts) {
		t.Fatalf("live record -tree %q fact count = %d, want %d", treeDirRel, len(live.Scope.Facts), len(committed.Scope.Facts))
	}
	for i := range committed.Scope.Facts {
		gotFact := normalizeForLiveCompare(live.Scope.Facts[i].Payload, absTree)
		wantFact := normalizeForLiveCompare(committed.Scope.Facts[i].Payload, absTree)
		if !reflect.DeepEqual(gotFact, wantFact) {
			t.Fatalf("live record -tree %q fact[%d] diverged from committed fixture:\ngot:  %#v\nwant: %#v",
				treeDirRel, i, gotFact, wantFact)
		}
	}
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
