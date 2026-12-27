// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package owners

import (
	"bufio"
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contentpolicy"
)

const satelliteBinaryEnv = "ESHU_COLLECTOR_GIT_SATELLITE_BINARY"

type satelliteCodeownersPrecedence struct {
	SatelliteVersion    string   `json:"satellite_version"`
	ProtocolVersion     string   `json:"protocol_version"`
	ContentPolicyDigest string   `json:"content_policy_digest"`
	CandidatePaths      []string `json:"candidate_paths"`
	PrecedenceTiers     []struct {
		Tier             string   `json:"tier"`
		PresentPaths     []string `json:"present_paths"`
		WinnerSourcePath string   `json:"winner_source_path"`
	} `json:"precedence_tiers"`
}

// TestCodeownersOwnershipCandidatePathsMatchCollector locks this package's
// candidatePaths to the pinned Git satellite collector's observed CODEOWNERS
// location precedence recorded in testdata/satellite_codeowners_precedence.v1.json
// and pinned to contentpolicy.DefaultContentStorePathPatternDigest. While the
// legacy in-tree collector/repo/codeowners/precedence.go still exists prior to
// Wave 3A-2b retirement, it also cross-checks its candidate list via go/ast
// without importing the retired package. When ESHU_COLLECTOR_GIT_SATELLITE_BINARY
// is set, it additionally runs a live satellite differential across all three
// precedence tiers.
func TestCodeownersOwnershipCandidatePathsMatchCollector(t *testing.T) {
	t.Parallel()

	contractPath := filepath.Join("testdata", "satellite_codeowners_precedence.v1.json")
	raw, err := os.ReadFile(contractPath)
	if err != nil {
		t.Fatalf("read satellite CODEOWNERS precedence fixture %q: %v", contractPath, err)
	}
	var recorded satelliteCodeownersPrecedence
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatalf("unmarshal %q: %v", contractPath, err)
	}
	if recorded.SatelliteVersion == "" || recorded.ProtocolVersion == "" {
		t.Fatalf("satellite CODEOWNERS precedence fixture %q missing version metadata: %+v", contractPath, recorded)
	}
	if recorded.ContentPolicyDigest != contentpolicy.DefaultContentStorePathPatternDigest {
		t.Fatalf("satellite CODEOWNERS precedence fixture %q content_policy_digest = %q, want %q (re-record against current eshu-collector-git satellite)",
			contractPath, recorded.ContentPolicyDigest, contentpolicy.DefaultContentStorePathPatternDigest)
	}
	if len(recorded.CandidatePaths) == 0 || len(recorded.PrecedenceTiers) != len(recorded.CandidatePaths) {
		t.Fatalf("invalid satellite CODEOWNERS precedence fixture %q: %+v", contractPath, recorded)
	}

	got := candidatePaths
	want := recorded.CandidatePaths
	if !reflect.DeepEqual(got, want) {
		t.Fatalf(
			"owners candidatePaths = %v, want satellite collector precedence = %v — "+
				"the reducer and Git satellite CODEOWNERS location lists have drifted; update both in lockstep",
			got, want,
		)
	}
	for i, tier := range recorded.PrecedenceTiers {
		if tier.WinnerSourcePath != got[i] {
			t.Fatalf("tier %q winner = %q, want candidatePaths[%d] = %q", tier.Tier, tier.WinnerSourcePath, i, got[i])
		}
		if !deltaTouchesCandidate([]string{tier.WinnerSourcePath}) {
			t.Fatalf("deltaTouchesCandidate([%q]) = false, want true", tier.WinnerSourcePath)
		}
	}

	// While the legacy in-tree precedence.go still exists prior to Wave 3A-2b
	// deletion, cross-check its candidatePathsByPrecedence slice via go/ast so
	// zero live parity is lost without importing the retired Go package.
	legacyPath := filepath.Join("..", "..", "..", "collector", "repo", "codeowners", "precedence.go")
	if _, err := os.Stat(legacyPath); err == nil {
		legacyPaths := parseStringSliceVar(t, legacyPath, "candidatePathsByPrecedence")
		if !reflect.DeepEqual(got, legacyPaths) {
			t.Fatalf("owners candidatePaths = %v, want legacy precedence.go candidatePathsByPrecedence = %v", got, legacyPaths)
		}
	}

	binary := strings.TrimSpace(os.Getenv(satelliteBinaryEnv))
	if binary == "" {
		return
	}
	verifyLiveSatelliteCodeownersPrecedence(t, binary, recorded)
}

func verifyLiveSatelliteCodeownersPrecedence(t *testing.T, binary string, recorded satelliteCodeownersPrecedence) {
	t.Helper()

	cleanBin := filepath.Clean(binary)
	for i, tier := range recorded.PrecedenceTiers {
		repoDir := t.TempDir()
		for _, rel := range tier.PresentPaths {
			full := filepath.Join(repoDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("mkdir %q: %v", full, err)
			}
			if err := os.WriteFile(full, []byte("*.go @org/team\n"), 0o600); err != nil {
				t.Fatalf("write %q: %v", full, err)
			}
		}

		reqBytes, err := json.Marshal(map[string]any{
			"protocol_version": recorded.ProtocolVersion,
			"claim": map[string]any{
				"component_id":   "dev.eshu.collector.git",
				"instance_id":    "owners-scope-test",
				"collector_kind": "git",
				"source_system":  "git",
				"scope":          map[string]any{"id": "codeowners-tier:" + tier.Tier, "kind": "repository"},
				"source_run_id":  "run-" + tier.Tier,
				"generation_id":  "gen-" + tier.Tier,
				"work_item_id":   "gen-" + tier.Tier,
				"fencing_token":  "1",
				"attempt":        1,
				"deadline":       "2030-01-01T00:00:00Z",
				"config_handle":  "gitsatellite:stdin",
			},
			"contract": map[string]any{
				"protocol_version": recorded.ProtocolVersion,
				"facts": []map[string]any{
					{"kind": "repository", "schema_versions": []string{"1.0.0"}, "source_confidence": []string{"observed"}},
					{"kind": "codeowners.ownership", "schema_versions": []string{"1.0.0"}, "source_confidence": []string{"observed"}},
				},
			},
			"config": map[string]any{"repo_path": repoDir, "display_name": "codeowners-" + tier.Tier},
		})
		if err != nil {
			t.Fatalf("marshal satellite request: %v", err)
		}

		cmd := exec.Command(cleanBin, "collect", "-sdk-stdio") // #nosec G204 -- test invokes caller-configured satellite binary path
		cmd.Stdin = bytes.NewReader(append(reqBytes, '\n'))
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("live satellite tier %q failed: %v\nstderr=%s", tier.Tier, err, stderr.String())
		}

		var winners []string
		scanner := bufio.NewScanner(&stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			var frame struct {
				Type string `json:"type"`
				Fact struct {
					Kind    string         `json:"kind"`
					Payload map[string]any `json:"payload"`
				} `json:"fact"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
				t.Fatalf("unmarshal satellite frame: %v", err)
			}
			if frame.Type == "fact" && frame.Fact.Kind == "codeowners.ownership" {
				if sp, _ := frame.Fact.Payload["source_path"].(string); sp != "" {
					winners = append(winners, sp)
				}
			}
		}
		if err := scanner.Err(); err != nil {
			t.Fatalf("scan satellite stdout: %v", err)
		}
		if len(winners) != 1 || winners[0] != candidatePaths[i] {
			t.Fatalf("live satellite tier %q winners = %v, want [%q]", tier.Tier, winners, candidatePaths[i])
		}
	}
}

func parseStringSliceVar(t *testing.T, path, name string) []string {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || vs.Names[0].Name != name || len(vs.Values) != 1 {
				continue
			}
			lit, ok := vs.Values[0].(*ast.CompositeLit)
			if !ok {
				t.Fatalf("%s in %s is not a composite literal", name, path)
			}
			out := make([]string, 0, len(lit.Elts))
			for _, elt := range lit.Elts {
				bl, ok := elt.(*ast.BasicLit)
				if !ok || bl.Kind != token.STRING {
					t.Fatalf("%s in %s contains non-string literal %T", name, path, elt)
				}
				val, err := strconv.Unquote(bl.Value)
				if err != nil {
					t.Fatalf("unquote %s in %s: %v", bl.Value, path, err)
				}
				out = append(out, val)
			}
			return out
		}
	}
	t.Fatalf("%s not found in %s", name, path)
	return nil
}
