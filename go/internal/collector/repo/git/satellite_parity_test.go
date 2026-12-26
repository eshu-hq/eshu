// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
)

type canonicalParityFact struct {
	FactKind         string         `json:"fact_kind"`
	StableFactKey    string         `json:"stable_fact_key"`
	IsTombstone      bool           `json:"is_tombstone"`
	SourceConfidence string         `json:"source_confidence"`
	Payload          map[string]any `json:"payload"`
}

func runParityGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=parity-test",
		"GIT_AUTHOR_EMAIL=parity@example.com",
		"GIT_COMMITTER_NAME=parity-test",
		"GIT_COMMITTER_EMAIL=parity@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeParityFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func createParityMultiLangRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	runParityGit(t, dir, "init", "-b", "main")
	writeParityFile(t, dir, "go.mod", "module github.com/acme/orders\n\ngo 1.24\n")
	writeParityFile(t, dir, "main.go", "package main\n\nimport \"fmt\"\n\nfunc ServeOrders() string {\n\treturn fmt.Sprintf(\"ok\")\n}\n\nfunc main() {\n\t_ = ServeOrders()\n}\n")
	writeParityFile(t, dir, "service.py", "def handle_order(order_id: str) -> str:\n    return f'order:{order_id}'\n")
	writeParityFile(t, dir, "web/app.ts", "export function renderOrder(id: string): string {\n  return `order-${id}`;\n}\n")
	writeParityFile(t, dir, "infra/main.tf", "resource \"aws_s3_bucket\" \"orders\" {\n  bucket = \"acme-orders-bucket\"\n}\n")
	writeParityFile(t, dir, "Dockerfile", "FROM alpine:3.21\nRUN echo hello\n")
	writeParityFile(t, dir, ".github/workflows/ci.yml", "name: ci\non: [push]\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n")
	writeParityFile(t, dir, ".npmrc", "//registry.npmjs.org/:_authToken=secret-token-value\n")
	writeParityFile(t, dir, "CODEOWNERS", "*.go @acme/backend\n")
	writeParityFile(t, dir, "README.md", "# Orders Service\n\nHandles order processing.\n")
	runParityGit(t, dir, "add", ".")
	runParityGit(t, dir, "commit", "-m", "initial multi-language corpus")
	head := runParityGit(t, dir, "rev-parse", "HEAD")
	return dir, head
}

func canonicalizeForParity(t *testing.T, envs []facts.Envelope) []canonicalParityFact {
	t.Helper()
	out := make([]canonicalParityFact, 0, len(envs))
	for _, env := range envs {
		// Round-trip payload through JSON so Go numeric types match across the
		// JSON wire boundary, and strip sensitive keys that the satellite's
		// share-safe policy explicitly redacts for collector.StreamValidator.
		raw, err := json.Marshal(env.Payload)
		if err != nil {
			t.Fatalf("marshal payload for %s/%s: %v", env.FactKind, env.StableFactKey, err)
		}
		var normalized map[string]any
		if err := json.Unmarshal(raw, &normalized); err != nil {
			t.Fatalf("unmarshal payload for %s/%s: %v", env.FactKind, env.StableFactKey, err)
		}
		stripWireRedactedKeys(normalized)
		out = append(out, canonicalParityFact{
			FactKind:         env.FactKind,
			StableFactKey:    env.StableFactKey,
			IsTombstone:      env.IsTombstone,
			SourceConfidence: env.SourceConfidence,
			Payload:          normalized,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FactKind != out[j].FactKind {
			return out[i].FactKind < out[j].FactKind
		}
		if out[i].StableFactKey != out[j].StableFactKey {
			return out[i].StableFactKey < out[j].StableFactKey
		}
		return !out[i].IsTombstone && out[j].IsTombstone
	})
	return out
}

func stripWireRedactedKeys(v any) {
	switch typed := v.(type) {
	case map[string]any:
		for k, child := range typed {
			if sdkcollector.IsSensitiveKeyName(k) {
				delete(typed, k)
				continue
			}
			if k == "indexed_at" {
				if s, ok := child.(string); ok && strings.TrimSpace(s) != "" {
					if _, err := time.Parse(time.RFC3339Nano, s); err == nil {
						typed[k] = "<rfc3339>"
						continue
					}
				}
			}
			stripWireRedactedKeys(child)
		}
	case []any:
		for _, elem := range typed {
			stripWireRedactedKeys(elem)
		}
	}
}

func collectLegacyFacts(
	t *testing.T,
	repoDir string,
	remoteURL string,
	selected SelectedRepository,
	sourceRunID string,
	observedAt time.Time,
) ([]facts.Envelope, time.Duration) {
	t.Helper()
	start := time.Now()
	snapshotter := NativeRepositorySnapshotter{
		Now: func() time.Time { return observedAt },
	}
	snapshot, err := snapshotter.SnapshotRepository(context.Background(), selected)
	if err != nil {
		t.Fatalf("legacy SnapshotRepository: %v", err)
	}
	if snapshot.RepoPath == "" {
		snapshot.RepoPath = repoDir
	}
	if snapshot.RemoteURL == "" {
		snapshot.RemoteURL = remoteURL
	}
	meta, err := repositoryidentity.MetadataFor(selected.DisplayName, repoDir, remoteURL)
	if err != nil {
		t.Fatalf("MetadataFor: %v", err)
	}
	gen := buildStreamingGenerationWithContext(
		context.Background(),
		repoDir,
		meta,
		sourceRunID,
		observedAt,
		snapshot,
		selected.IsDependency,
		selected.Ref,
	)
	var out []facts.Envelope
	for env := range gen.Facts {
		out = append(out, env)
	}
	if gen.FactStreamErr != nil {
		if err := gen.FactStreamErr(); err != nil {
			t.Fatalf("legacy FactStreamErr: %v", err)
		}
	}
	return out, time.Since(start)
}

func collectSatelliteFacts(
	t *testing.T,
	bin string,
	repoDir string,
	remoteURL string,
	selected SelectedRepository,
	sourceRunID string,
	observedAt time.Time,
) ([]facts.Envelope, time.Duration) {
	t.Helper()
	meta, err := repositoryidentity.MetadataFor(selected.DisplayName, repoDir, remoteURL)
	if err != nil {
		t.Fatalf("MetadataFor: %v", err)
	}
	scopeValue := buildScope(meta, selected.Ref)
	genSpec := buildGeneration(scopeValue.ScopeID, sourceRunID, repoDir, observedAt, "", selected.SourceCommitSHA, selected.Delta)
	if selected.Delta {
		genSpec.DeltaBaselineCommitSHA = selected.DeltaBaselineCommitSHA
		genSpec.DeltaUnionBaseCommitSHA = selected.DeltaUnionBaseCommitSHA
	}

	client := gitsatellite.Client{
		BinaryPath: bin,
	}
	start := time.Now()
	collected, err := client.StreamRepository(context.Background(), gitsatellite.CollectRequest{
		InstanceID:              "parity-test",
		Scope:                   scopeValue,
		Generation:              genSpec,
		SourceRunID:             sourceRunID,
		ObservedAt:              observedAt,
		Deadline:                time.Now().UTC().Add(5 * time.Minute),
		RepoPath:                repoDir,
		RemoteURL:               remoteURL,
		DisplayName:             selected.DisplayName,
		FileTargets:             selected.FileTargets,
		DeletedRelativePaths:    selected.DeletedRelativePaths,
		DeltaBaselineCommitSHA:  selected.DeltaBaselineCommitSHA,
		DeltaUnionBaseCommitSHA: selected.DeltaUnionBaseCommitSHA,
		SourceCommitSHA:         selected.SourceCommitSHA,
	})
	if err != nil {
		t.Fatalf("satellite StreamRepository: %v", err)
	}
	var out []facts.Envelope
	for env := range collected.Facts {
		out = append(out, env)
	}
	if err := collected.FactStreamErr(); err != nil {
		t.Fatalf("satellite FactStreamErr: %v", err)
	}
	return out, time.Since(start)
}

func assertCanonicalParity(t *testing.T, label string, legacyEnvs, satEnvs []facts.Envelope) {
	t.Helper()
	legacyCanon := canonicalizeForParity(t, legacyEnvs)
	satCanon := canonicalizeForParity(t, satEnvs)

	if len(legacyCanon) != len(satCanon) {
		legacySet := make(map[string]struct{}, len(legacyCanon))
		satSet := make(map[string]struct{}, len(satCanon))
		for _, f := range legacyCanon {
			legacySet[f.FactKind+"|"+f.StableFactKey] = struct{}{}
		}
		for _, f := range satCanon {
			satSet[f.FactKind+"|"+f.StableFactKey] = struct{}{}
		}
		var onlyLegacy, onlySat []string
		for k := range legacySet {
			if _, ok := satSet[k]; !ok {
				onlyLegacy = append(onlyLegacy, k)
			}
		}
		for k := range satSet {
			if _, ok := legacySet[k]; !ok {
				onlySat = append(onlySat, k)
			}
		}
		sort.Strings(onlyLegacy)
		sort.Strings(onlySat)
		t.Fatalf("%s: fact count mismatch legacy=%d satellite=%d\nonlyLegacy=%v\nonlySatellite=%v",
			label, len(legacyCanon), len(satCanon), onlyLegacy, onlySat)
	}

	for i := range legacyCanon {
		if legacyCanon[i].FactKind != satCanon[i].FactKind ||
			legacyCanon[i].StableFactKey != satCanon[i].StableFactKey ||
			legacyCanon[i].IsTombstone != satCanon[i].IsTombstone ||
			legacyCanon[i].SourceConfidence != satCanon[i].SourceConfidence {
			t.Fatalf("%s[%d]: header mismatch:\nlegacy=%+v\nsatellite=%+v", label, i, legacyCanon[i], satCanon[i])
		}
		if !reflect.DeepEqual(legacyCanon[i].Payload, satCanon[i].Payload) {
			lb, _ := json.MarshalIndent(legacyCanon[i].Payload, "", "  ")
			sb, _ := json.MarshalIndent(satCanon[i].Payload, "", "  ")
			t.Fatalf("%s[%d] (%s|%s): payload mismatch:\n--- legacy ---\n%s\n--- satellite ---\n%s",
				label, i, legacyCanon[i].FactKind, legacyCanon[i].StableFactKey, string(lb), string(sb))
		}
	}
}

// TestSatelliteVsLegacyNativeSnapshotterParityAndTiming proves P3.1 (canonical
// fact stream parity over full multi-language repo + delta sync + tombstones)
// and records P3.2 wall-time comparison (streaming satellite vs in-process).
func TestSatelliteVsLegacyNativeSnapshotterParityAndTiming(t *testing.T) {
	bin := strings.TrimSpace(os.Getenv(gitsatellite.BinaryEnv))
	if bin == "" {
		t.Skipf("set %s to run live satellite parity proof", gitsatellite.BinaryEnv)
	}

	client := gitsatellite.Client{BinaryPath: bin}
	info, err := client.VerifyReadiness(context.Background())
	if err != nil {
		t.Fatalf("VerifyReadiness(%q) error = %v", bin, err)
	}
	t.Logf("P3.1 satellite readiness: version=%s parser=%s protocol=%s digest=%s",
		info.Version, info.ParserVersion, info.ProtocolVersion, info.ContentPolicyDigest)

	repoDir, commitA := createParityMultiLangRepo(t)
	const remoteURL = "https://github.com/acme/orders.git"
	observedAt := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	const sourceRunID = "parity-run-full-1"

	gitRefs, err := localGitRefs(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("collectLocalGitRefs: %v", err)
	}
	fullSelected := SelectedRepository{
		RepoPath:        repoDir,
		RemoteURL:       remoteURL,
		DisplayName:     "orders",
		GitRefs:         gitRefs,
		SourceCommitSHA: commitA,
	}

	// P3.1a: Full multi-language repository parity.
	legacyFull, _ := collectLegacyFacts(t, repoDir, remoteURL, fullSelected, sourceRunID, observedAt)
	satFull, _ := collectSatelliteFacts(t, bin, repoDir, remoteURL, fullSelected, sourceRunID, observedAt)
	assertCanonicalParity(t, "full-multi-lang", legacyFull, satFull)
	t.Logf("P3.1a full multi-language parity PASSED: %d canonical facts identical", len(satFull))

	// P3.2: Wall-time comparison over 5 warm runs (in-process vs streaming satellite).
	const runs = 5
	var legacyTotal, satTotal time.Duration
	for i := 0; i < runs; i++ {
		_, ld := collectLegacyFacts(t, repoDir, remoteURL, fullSelected, sourceRunID, observedAt)
		_, sd := collectSatelliteFacts(t, bin, repoDir, remoteURL, fullSelected, sourceRunID, observedAt)
		legacyTotal += ld
		satTotal += sd
	}
	legacyAvg := legacyTotal / runs
	satAvg := satTotal / runs
	t.Logf("P3.2 timing (%d runs, %d facts): in-process avg=%s, streaming satellite avg=%s (overhead=%s)",
		runs, len(satFull), legacyAvg.Round(time.Millisecond), satAvg.Round(time.Millisecond), (satAvg - legacyAvg).Round(time.Millisecond))

	// P3.1b: Delta sync + tombstones parity.
	writeParityFile(t, repoDir, "main.go", "package main\n\nimport \"fmt\"\n\nfunc ServeOrdersV2() string {\n\treturn fmt.Sprintf(\"ok-v2\")\n}\n\nfunc main() {\n\t_ = ServeOrdersV2()\n}\n")
	writeParityFile(t, repoDir, "extra.py", "def compute_total(a: int, b: int) -> int:\n    return a + b\n")
	if err := os.Remove(filepath.Join(repoDir, "service.py")); err != nil {
		t.Fatalf("remove service.py: %v", err)
	}
	runParityGit(t, repoDir, "add", "-A")
	runParityGit(t, repoDir, "commit", "-m", "delta update with deletion")
	commitB := runParityGit(t, repoDir, "rev-parse", "HEAD")

	gitRefsDelta, err := localGitRefs(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("collectLocalGitRefs(delta): %v", err)
	}
	deltaSelected := SelectedRepository{
		RepoPath:                repoDir,
		RemoteURL:               remoteURL,
		DisplayName:             "orders",
		GitRefs:                 gitRefsDelta,
		Delta:                   true,
		FileTargets:             []string{filepath.Join(repoDir, "main.go"), filepath.Join(repoDir, "extra.py")},
		DeletedRelativePaths:    []string{"service.py"},
		DeltaBaselineCommitSHA:  commitA,
		DeltaUnionBaseCommitSHA: commitA,
		SourceCommitSHA:         commitB,
	}
	const deltaRunID = "parity-run-delta-1"
	legacyDelta, _ := collectLegacyFacts(t, repoDir, remoteURL, deltaSelected, deltaRunID, observedAt.Add(time.Minute))
	satDelta, _ := collectSatelliteFacts(t, bin, repoDir, remoteURL, deltaSelected, deltaRunID, observedAt.Add(time.Minute))
	assertCanonicalParity(t, "delta-with-tombstones", legacyDelta, satDelta)

	tombstones := 0
	for _, env := range satDelta {
		if env.IsTombstone {
			tombstones++
		}
	}
	if tombstones < 2 {
		t.Fatalf("delta tombstones = %d, want >= 2 (file + content for deleted service.py)", tombstones)
	}
	t.Logf("P3.1b delta + tombstones parity PASSED: %d canonical facts identical (%d tombstones)", len(satDelta), tombstones)
}
