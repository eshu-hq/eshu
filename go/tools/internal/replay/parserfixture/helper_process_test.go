// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserfixture_test

import (
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/replay"
	"github.com/eshu-hq/eshu/go/tools/internal/replay/parserfixture"
)

const helperModeEnv = "ESHU_PARSERFIXTURE_HELPER_MODE"

// testSatelliteBinary returns the live satellite binary when configured via
// ESHU_COLLECTOR_GIT_SATELLITE_BINARY, or a hermetic helper-process stub
// implementing `record -tree` otherwise.
func testSatelliteBinary(t *testing.T) string {
	t.Helper()
	if bin := strings.TrimSpace(os.Getenv(gitsatellite.BinaryEnv)); bin != "" {
		return bin
	}
	return buildStubRecordSatellite(t, "walk-tree")
}

func buildStubRecordSatellite(t *testing.T, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	scriptPath := filepath.Join(t.TempDir(), "fake-git-satellite")
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("export " + helperModeEnv + "=" + shellQuote(mode) + "\n")
	b.WriteString("exec " + shellQuote(exe) + " -test.run=^TestParserFixtureSatelliteHelperProcess$ -- \"$@\"\n")
	// #nosec G306 -- test helper executable script inside t.TempDir.
	if err := os.WriteFile(scriptPath, []byte(b.String()), 0o755); err != nil {
		t.Fatalf("write stub satellite: %v", err)
	}
	return scriptPath
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func TestParserFixtureSatelliteHelperProcess(t *testing.T) {
	mode := os.Getenv(helperModeEnv)
	if mode == "" {
		return
	}
	var args []string
	for i, arg := range os.Args {
		if arg == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	runHelperRecord(mode, args)
	os.Exit(0)
}

func runHelperRecord(mode string, args []string) {
	if len(args) == 0 || args[0] != "record" {
		_, _ = os.Stderr.WriteString("expected record subcommand\n")
		os.Exit(2)
	}
	fsFlags := flag.NewFlagSet("record", flag.ContinueOnError)
	tree := fsFlags.String("tree", "", "")
	repoID := fsFlags.String("repo-id", "", "")
	scopeID := fsFlags.String("scope-id", "", "")
	if err := fsFlags.Parse(args[1:]); err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(2)
	}

	switch mode {
	case "exit-fail":
		_, _ = os.Stderr.WriteString("fatal: satellite record failed on tree\n")
		os.Exit(1)
	case "stderr-secret-fail":
		_, _ = os.Stderr.WriteString("fatal: failed auth https://x-access-token:ghp_SuperSecretToken987654@github.com/acme/repo.git Bearer eyJsecretToken token=glpat-GitLabSecret123 password=my_db_pass\n")
		os.Exit(1)
	case "env-audit":
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			switch k {
			case "ESHU_GIT_TOKEN", "GITHUB_TOKEN", "GITLAB_TOKEN",
				"ESHU_POSTGRES_DSN", "ESHU_NEO4J_PASSWORD", "DATABASE_URL":
				_, _ = os.Stderr.WriteString("leaked parent secret env key: " + k + "\n")
				os.Exit(1)
			}
		}
		runHelperWalkTree(*tree, *repoID, *scopeID)
		return
	case "fencing-token":
		emitStubFile(parserfixture.File{
			Language:      "git",
			SchemaVersion: parserfixture.SchemaVersionV1,
			Scope: parserfixture.Scope{
				ScopeID:       *scopeID,
				SourceSystem:  "git",
				ScopeKind:     "repository",
				CollectorKind: "git",
				GenerationID:  replay.DerivedGenerationID(*scopeID),
				ObservedAt:    time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC),
				RepoID:        *repoID,
				Facts: []parserfixture.Fact{
					{
						FactKind:         "file",
						StableFactKey:    "file:" + *repoID + ":explicit.go",
						CollectorKind:    "git",
						FencingToken:     7,
						SourceConfidence: "observed",
						SourceURI:        filepath.Join(*tree, "explicit.go"),
						Payload:          map[string]any{"relative_path": "explicit.go"},
					},
					{
						FactKind:         "file",
						StableFactKey:    "file:" + *repoID + ":omitted.go",
						CollectorKind:    "git",
						SourceConfidence: "observed",
						SourceURI:        filepath.Join(*tree, "omitted.go"),
						Payload:          map[string]any{"relative_path": "omitted.go"},
					},
				},
			},
		})
		return
	case "bad-json":
		_, _ = os.Stdout.WriteString("{not-valid-json")
		return
	case "invalid-fixture":
		_, _ = os.Stdout.WriteString(`{"language":"git","schema_version":"1","scope":{"scope_id":"` + *scopeID + `","source_system":"git","scope_kind":"repository","collector_kind":"git","generation_id":"g1","observed_at":"2000-01-01T00:00:00Z","repo_id":"` + *repoID + `","facts":[{"fact_kind":"file","stable_fact_key":"file:` + *repoID + `:a.go","payload":{}}]}}`)
		return
	case "wrong-scope", "wrong-repo-id", "wrong-source-system", "wrong-scope-kind", "wrong-collector-kind":
		sc := parserfixture.Scope{
			ScopeID:       *scopeID,
			SourceSystem:  "git",
			ScopeKind:     "repository",
			CollectorKind: "git",
			GenerationID:  replay.DerivedGenerationID(*scopeID),
			ObservedAt:    time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC),
			RepoID:        *repoID,
			Facts: []parserfixture.Fact{
				{
					FactKind:         "file",
					StableFactKey:    "file:" + *repoID + ":a.go",
					CollectorKind:    "git",
					SourceConfidence: "observed",
					SourceURI:        filepath.Join(*tree, "a.go"),
					Payload:          map[string]any{"relative_path": "a.go"},
				},
			},
		}
		switch mode {
		case "wrong-scope":
			sc.ScopeID = "parser_fixture:unexpected"
		case "wrong-repo-id":
			sc.RepoID = "unexpected-repo"
		case "wrong-source-system":
			sc.SourceSystem = "github"
		case "wrong-scope-kind":
			sc.ScopeKind = "organization"
		case "wrong-collector-kind":
			sc.CollectorKind = "terraform"
		}
		emitStubFile(parserfixture.File{
			Language:      "git",
			SchemaVersion: parserfixture.SchemaVersionV1,
			Scope:         sc,
		})
		return
	case "sleep":
		time.Sleep(30 * time.Second)
		return
	case "walk-tree":
		runHelperWalkTree(*tree, *repoID, *scopeID)
		return
	default:
		_, _ = os.Stderr.WriteString("unknown helper mode: " + mode + "\n")
		os.Exit(2)
	}
}

func runHelperWalkTree(tree, repoID, scopeID string) {
	var paths []string
	walkErr := filepath.WalkDir(tree, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if walkErr != nil {
		_, _ = os.Stderr.WriteString("walk tree: " + walkErr.Error() + "\n")
		os.Exit(1)
	}
	if len(paths) == 0 {
		_, _ = os.Stderr.WriteString("parserfixture: no parseable files under " + tree + "\n")
		os.Exit(1)
	}
	sort.Strings(paths)

	facts := make([]parserfixture.Fact, 0, len(paths))
	for _, p := range paths {
		rel := filepath.Base(p)
		if filepath.IsAbs(tree) {
			if r, err := filepath.Rel(tree, p); err == nil {
				rel = filepath.ToSlash(r)
			}
		}
		lang := helperLanguageForPath(p)
		facts = append(facts, parserfixture.Fact{
			FactKind:         "file",
			StableFactKey:    "file:" + repoID + ":" + rel,
			CollectorKind:    "git",
			SourceConfidence: "observed",
			SourceURI:        p,
			Payload: map[string]any{
				"graph_id":      repoID + ":" + rel,
				"graph_kind":    "file",
				"is_dependency": false,
				"language":      lang,
				"relative_path": rel,
				"repo_id":       repoID,
				"parsed_file_data": map[string]any{
					"lang":      lang,
					"path":      p,
					"repo_path": tree,
					"fingerprint_stats": map[string]any{
						"fingerprinted": 1,
						"micros_total":  42,
					},
				},
			},
		})
	}
	emitStubFile(parserfixture.File{
		Language:      "git",
		SchemaVersion: parserfixture.SchemaVersionV1,
		Scope: parserfixture.Scope{
			ScopeID:       scopeID,
			SourceSystem:  "git",
			ScopeKind:     "repository",
			CollectorKind: "git",
			GenerationID:  replay.DerivedGenerationID(scopeID),
			ObservedAt:    time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC),
			RepoID:        repoID,
			Facts:         facts,
		},
	})
}

func emitStubFile(file parserfixture.File) {
	envelope := struct {
		parserfixture.File
		SourceSHA256 string `json:"source_sha256"`
	}{
		File:         file,
		SourceSHA256: "stub-source-sha256",
	}
	if err := json.NewEncoder(os.Stdout).Encode(envelope); err != nil {
		_, _ = os.Stderr.WriteString("encode stub fixture: " + err.Error() + "\n")
		os.Exit(1)
	}
}

func helperLanguageForPath(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "go"
	case ".tf", ".hcl":
		return "hcl"
	case ".yaml", ".yml":
		return "yaml"
	case ".json":
		return "json"
	default:
		return "text"
	}
}
