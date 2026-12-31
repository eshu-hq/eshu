// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
)

type delegatedReachabilityLoader struct {
	stubSupplyChainImpactFactLoader
	kindCalls    [][]string
	activeCalls  int
	pythonScopes []reach.PythonReachabilityRepositoryScope
	pythonFiles  []facts.Envelope
	pythonErr    error
	jvmCalls     int
	jvmFiles     []facts.Envelope
	activeFiles  []facts.Envelope
}

func (l *delegatedReachabilityLoader) ListFactsByKind(
	ctx context.Context,
	scopeID string,
	generationID string,
	factKinds []string,
) ([]facts.Envelope, error) {
	l.kindCalls = append(l.kindCalls, slices.Clone(factKinds))
	return l.stubSupplyChainImpactFactLoader.ListFactsByKind(ctx, scopeID, generationID, factKinds)
}

func (l *delegatedReachabilityLoader) ListActiveSupplyChainImpactFacts(
	ctx context.Context,
	filter SupplyChainImpactFactFilter,
) ([]facts.Envelope, bool, error) {
	l.activeCalls++
	if len(filter.FileRepositoryIDs) > 0 && filter.FileFold != nil {
		fileAdder, ok := filter.FileFold.(interface{ Add(facts.Envelope) bool })
		if !ok {
			return nil, false, errors.New("delegated loader: file fold snapshot does not implement Add")
		}
		for _, env := range l.activeFiles {
			fileAdder.Add(env)
		}
	}
	return l.stubSupplyChainImpactFactLoader.ListActiveSupplyChainImpactFacts(ctx, filter)
}

func (l *delegatedReachabilityLoader) FoldPythonReachabilityFiles(
	_ context.Context,
	scopeID string,
	generationID string,
	_ string,
	_ []string,
	fold contractsupply.FileFoldSnapshot,
) (int, int64, error) {
	l.pythonScopes = append(l.pythonScopes, reach.PythonReachabilityRepositoryScope{
		ScopeID:      scopeID,
		GenerationID: generationID,
	})
	if l.pythonErr != nil {
		return 0, 0, l.pythonErr
	}
	folded := 0
	for _, env := range l.pythonFiles {
		added, err := facts.FoldAdd(fold, env)
		if err != nil {
			return folded, int64(folded * 128), err
		}
		if added {
			folded++
		}
	}
	return folded, int64(folded * 128), nil
}

func (l *delegatedReachabilityLoader) ListActiveJVMReachabilityFacts(
	_ context.Context,
	_ JVMReachabilityFactFilter,
) ([]facts.Envelope, error) {
	l.jvmCalls++
	return slices.Clone(l.jvmFiles), nil
}

type partialReachabilityNoJVM struct {
	stubSupplyChainImpactFactLoader
	kindCalls [][]string
}

func (l *partialReachabilityNoJVM) ListFactsByKind(ctx context.Context, scopeID, genID string, kinds []string) ([]facts.Envelope, error) {
	l.kindCalls = append(l.kindCalls, slices.Clone(kinds))
	return l.stubSupplyChainImpactFactLoader.ListFactsByKind(ctx, scopeID, genID, kinds)
}

func (l *partialReachabilityNoJVM) FoldPythonReachabilityFiles(context.Context, string, string, string, []string, contractsupply.FileFoldSnapshot) (int, int64, error) {
	return 0, 0, nil
}

type partialReachabilityNoPython struct {
	stubSupplyChainImpactFactLoader
	kindCalls [][]string
}

func (l *partialReachabilityNoPython) ListFactsByKind(ctx context.Context, scopeID, genID string, kinds []string) ([]facts.Envelope, error) {
	l.kindCalls = append(l.kindCalls, slices.Clone(kinds))
	return l.stubSupplyChainImpactFactLoader.ListFactsByKind(ctx, scopeID, genID, kinds)
}

func (l *partialReachabilityNoPython) ListActiveJVMReachabilityFacts(context.Context, JVMReachabilityFactFilter) ([]facts.Envelope, error) {
	return nil, nil
}

type partialReachabilityNoActive struct {
	kindCalls [][]string
}

func (l *partialReachabilityNoActive) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

func (l *partialReachabilityNoActive) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	l.kindCalls = append(l.kindCalls, slices.Clone(kinds))
	return nil, nil
}

func (l *partialReachabilityNoActive) FoldPythonReachabilityFiles(context.Context, string, string, string, []string, contractsupply.FileFoldSnapshot) (int, int64, error) {
	return 0, 0, nil
}

func (l *partialReachabilityNoActive) ListActiveJVMReachabilityFacts(context.Context, JVMReachabilityFactFilter) ([]facts.Envelope, error) {
	return nil, nil
}

func TestSupplyChainImpactScopeFileDelegation(t *testing.T) {
	now := time.Date(2026, time.August, 3, 12, 0, 0, 0, time.UTC)
	intent := reducercontract.Intent{
		IntentID:     "intent-13009",
		ScopeID:      "git-repository-scope:repository:r_13009",
		GenerationID: "gen-13009",
		Domain:       reducercontract.DomainSupplyChainImpact,
	}

	t.Run("wired_loader_omits_file_from_scope_load_and_delegates_python_own_scope", func(t *testing.T) {
		loader := &delegatedReachabilityLoader{
			stubSupplyChainImpactFactLoader: stubSupplyChainImpactFactLoader{
				scopeFacts: []facts.Envelope{
					{
						FactID:       "cons-py",
						ScopeID:      intent.ScopeID,
						GenerationID: intent.GenerationID,
						FactKind:     correlation.PackageConsumptionFactKind,
						ObservedAt:   now,
						Payload: map[string]any{
							"package_id":        "pkg:pypi/requests",
							"relationship_kind": "consumption",
							"ecosystem":         "pypi",
							"repository_id":     "repository:r_13009",
							"dependency_range":  "2.31.0",
						},
					},
					{
						FactID:       "cve-py",
						ScopeID:      "vuln-intel://osv/pypi",
						GenerationID: "gen-osv",
						FactKind:     chain.VulnerabilityCVEFactKind,
						ObservedAt:   now,
						Payload:      map[string]any{"cve_id": "CVE-2026-13009", "advisory_id": "CVE-2026-13009"},
					},
					{
						FactID:       "ap-py",
						ScopeID:      "vuln-intel://osv/pypi",
						GenerationID: "gen-osv",
						FactKind:     chain.VulnerabilityAffectedPackageFactKind,
						ObservedAt:   now,
						Payload: map[string]any{
							"cve_id":            "CVE-2026-13009",
							"advisory_id":       "CVE-2026-13009",
							"package_id":        "pkg:pypi/requests",
							"ecosystem":         "pypi",
							"package_name":      "requests",
							"affected_versions": []any{"2.31.0"},
							"fixed_versions":    []any{"2.32.0"},
						},
					},
				},
			},
			pythonFiles: []facts.Envelope{
				{
					FactID:       "py-file-1",
					ScopeID:      intent.ScopeID,
					GenerationID: intent.GenerationID,
					FactKind:     factload.FactKindFile,
					ObservedAt:   now,
					Payload: map[string]any{
						"repo_id":       "repository:r_13009",
						"relative_path": "app.py",
						"parsed_file_data": map[string]any{
							"language": "python",
							"imports":  []any{map[string]any{"name": "requests", "lang": "python"}},
						},
					},
				},
			},
		}
		writer := &recordingSupplyChainImpactWriter{}
		handler := SupplyChainImpactHandler{
			FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
			FactLoader:         loader,
			Writer:             writer,
		}
		result, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(loader.kindCalls) != 1 {
			t.Fatalf("ListFactsByKind calls = %d, want 1", len(loader.kindCalls))
		}
		if slices.Contains(loader.kindCalls[0], factload.FactKindFile) {
			t.Fatalf("load_scope_facts still requested FactKindFile when all 3 reachability loaders are wired: %v", loader.kindCalls[0])
		}
		if got := result.SubSignals["scope_files_delegated"]; got != 1 {
			t.Fatalf("SubSignals[scope_files_delegated] = %v, want 1", got)
		}
		if len(loader.pythonScopes) != 1 || loader.pythonScopes[0].ScopeID != intent.ScopeID || loader.pythonScopes[0].GenerationID != intent.GenerationID {
			t.Fatalf("python fallback scopes = %+v, want [%s/%s]", loader.pythonScopes, intent.ScopeID, intent.GenerationID)
		}

		// Non-git scope skips the git-repository own-scope fallback cleanly.
		nonGitLoader := &delegatedReachabilityLoader{stubSupplyChainImpactFactLoader: loader.stubSupplyChainImpactFactLoader}
		nonGitHandler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: nonGitLoader, Writer: &recordingSupplyChainImpactWriter{}}
		if _, err := nonGitHandler.loadPythonReachabilityEvidenceFacts(context.Background(), reducercontract.Intent{ScopeID: "repository:r_13009", GenerationID: intent.GenerationID}, loader.scopeFacts); err != nil {
			t.Fatalf("non-git scope loadPythonReachabilityEvidenceFacts() error = %v", err)
		}
		if len(nonGitLoader.pythonScopes) != 0 {
			t.Fatalf("non-git scope pythonScopes = %+v, want empty", nonGitLoader.pythonScopes)
		}

		// Git-repository intent outside repositoryIDs skips the own-scope fallback.
		otherLoader := &delegatedReachabilityLoader{stubSupplyChainImpactFactLoader: loader.stubSupplyChainImpactFactLoader}
		otherHandler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: otherLoader, Writer: &recordingSupplyChainImpactWriter{}}
		if _, err := otherHandler.loadPythonReachabilityEvidenceFacts(context.Background(), reducercontract.Intent{ScopeID: "git-repository-scope:repository:r_unrelated", GenerationID: intent.GenerationID}, loader.scopeFacts); err != nil {
			t.Fatalf("unrelated git scope loadPythonReachabilityEvidenceFacts() error = %v", err)
		}
		if len(otherLoader.pythonScopes) != 0 {
			t.Fatalf("unrelated git scope pythonScopes = %+v, want empty", otherLoader.pythonScopes)
		}

		// Blank generation ID skips own-scope fallback cleanly.
		blankLoader := &delegatedReachabilityLoader{stubSupplyChainImpactFactLoader: loader.stubSupplyChainImpactFactLoader}
		blankHandler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: blankLoader, Writer: &recordingSupplyChainImpactWriter{}}
		if _, err := blankHandler.loadPythonReachabilityEvidenceFacts(context.Background(), reducercontract.Intent{ScopeID: intent.ScopeID}, loader.scopeFacts); err != nil {
			t.Fatalf("blank gen loadPythonReachabilityEvidenceFacts() error = %v", err)
		}
		if len(blankLoader.pythonScopes) != 0 {
			t.Fatalf("blank gen pythonScopes = %+v, want empty", blankLoader.pythonScopes)
		}

		// Python reachability loader errors remain wrapped through Handle.
		pyBoom := errors.New("python fold failed")
		errLoader := &delegatedReachabilityLoader{stubSupplyChainImpactFactLoader: loader.stubSupplyChainImpactFactLoader, pythonErr: pyBoom}
		errHandler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: errLoader, Writer: &recordingSupplyChainImpactWriter{}}
		if _, err := errHandler.Handle(context.Background(), intent); !errors.Is(err, pyBoom) {
			t.Fatalf("Handle() python err = %v, want wrapped %v", err, pyBoom)
		}
	})

	t.Run("polyglot_jvm_runs_before_python_fold_so_java_files_are_not_dropped", func(t *testing.T) {
		javaFile := facts.Envelope{
			FactID:       "java-file-1",
			ScopeID:      intent.ScopeID,
			GenerationID: intent.GenerationID,
			FactKind:     factload.FactKindFile,
			ObservedAt:   now,
			Payload: map[string]any{
				"repo_id":       "repository:r_13009",
				"relative_path": "src/App.java",
				"parsed_file_data": map[string]any{
					"lang":    "java",
					"imports": []any{map[string]any{"full_import_name": "org.apache.logging.log4j.LogManager"}},
				},
			},
		}
		loader := &delegatedReachabilityLoader{
			stubSupplyChainImpactFactLoader: stubSupplyChainImpactFactLoader{
				scopeFacts: []facts.Envelope{
					{
						FactID:       "dep-maven-1",
						ScopeID:      intent.ScopeID,
						GenerationID: intent.GenerationID,
						FactKind:     factload.FactKindContentEntity,
						ObservedAt:   now,
						Payload: map[string]any{
							"repo_id":       "repository:r_13009",
							"relative_path": "pom.xml",
							"entity_type":   "Variable",
							"entity_name":   "org.apache.logging.log4j:log4j-core",
							"entity_metadata": map[string]any{
								"config_kind":                 "dependency",
								"package_manager":             "maven",
								"value":                       "2.14.1",
								"installed_version":           "2.14.1",
								"lockfile":                    true,
								"dependency_resolution_state": "resolved",
								"package_api_identity_source": "pom_xml",
								"package_api_packages":        []any{"org.apache.logging.log4j"},
							},
						},
					},
					{
						FactID:       "cons-py-2",
						ScopeID:      intent.ScopeID,
						GenerationID: intent.GenerationID,
						FactKind:     correlation.PackageConsumptionFactKind,
						ObservedAt:   now,
						Payload: map[string]any{
							"package_id":        "pkg:pypi/requests",
							"relationship_kind": "consumption",
							"ecosystem":         "pypi",
							"repository_id":     "repository:r_13009",
							"dependency_range":  "2.31.0",
						},
					},
					{
						FactID:       "cve-mvn-2",
						ScopeID:      "vuln-intel://osv/maven",
						GenerationID: "gen-osv",
						FactKind:     chain.VulnerabilityCVEFactKind,
						ObservedAt:   now,
						Payload:      map[string]any{"cve_id": "CVE-2026-13099", "advisory_id": "CVE-2026-13099"},
					},
					{
						FactID:       "ap-mvn-2",
						ScopeID:      "vuln-intel://osv/maven",
						GenerationID: "gen-osv",
						FactKind:     chain.VulnerabilityAffectedPackageFactKind,
						ObservedAt:   now,
						Payload: map[string]any{
							"cve_id":            "CVE-2026-13099",
							"advisory_id":       "CVE-2026-13099",
							"package_id":        "pkg:maven/org.apache.logging.log4j/log4j-core",
							"ecosystem":         "maven",
							"package_name":      "org.apache.logging.log4j:log4j-core",
							"affected_versions": []any{"2.14.1"},
							"fixed_versions":    []any{"2.17.1"},
						},
					},
				},
			},
			// Simulate FoldPythonReachabilityFiles visiting javaFile as well.
			pythonFiles: []facts.Envelope{javaFile},
			jvmFiles:    []facts.Envelope{javaFile},
		}
		writer := &recordingSupplyChainImpactWriter{}
		handler := SupplyChainImpactHandler{
			FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
			FactLoader:         loader,
			Writer:             writer,
		}
		// Seed dep-maven via active facts so jvmReachabilityFactFilter sees it.
		loader.active = []facts.Envelope{loader.scopeFacts[0]}
		loader.scopeFacts = loader.scopeFacts[1:]
		if _, err := handler.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if loader.jvmCalls != 1 {
			t.Fatalf("jvmCalls = %d, want 1", loader.jvmCalls)
		}
		var gotReach string
		for _, f := range writer.write.Findings {
			if f.CVEID == "CVE-2026-13099" {
				gotReach = f.RuntimeReachability
			}
		}
		if gotReach != reach.JvmRuntimeReachabilityPackageAPIReachable {
			t.Fatalf("polyglot CVE-2026-13099 RuntimeReachability = %q, want %q", gotReach, reach.JvmRuntimeReachabilityPackageAPIReachable)
		}
	})

	t.Run("partial_loaders_retain_file_in_scope_load", func(t *testing.T) {
		cases := []struct {
			name   string
			loader factload.FactLoader
		}{
			{
				name: "missing_jvm",
				loader: func() factload.FactLoader {
					return &partialReachabilityNoJVM{}
				}(),
			},
			{
				name: "missing_python",
				loader: func() factload.FactLoader {
					return &partialReachabilityNoPython{}
				}(),
			},
			{
				name: "missing_active",
				loader: func() factload.FactLoader {
					return &partialReachabilityNoActive{}
				}(),
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				handler := SupplyChainImpactHandler{
					FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
					FactLoader:         tc.loader,
					Writer:             &recordingSupplyChainImpactWriter{},
				}
				kinds, delegated := handler.scopeFactKindsForLoad()
				if delegated {
					t.Fatalf("%s: delegated = true, want false", tc.name)
				}
				if !slices.Contains(kinds, factload.FactKindFile) {
					t.Fatalf("%s: scopeFactKindsForLoad() omitted FactKindFile", tc.name)
				}
				res, err := handler.Handle(context.Background(), intent)
				if err != nil {
					t.Fatalf("Handle() error = %v", err)
				}
				if got := res.SubSignals["scope_files_delegated"]; got != 0 {
					t.Fatalf("SubSignals[scope_files_delegated] = %v, want 0", got)
				}
			})
		}
	})

	t.Run("wired_loader_delegates_jsts_files_via_active_file_fold", func(t *testing.T) {
		loader := &delegatedReachabilityLoader{
			stubSupplyChainImpactFactLoader: stubSupplyChainImpactFactLoader{
				scopeFacts: []facts.Envelope{
					{
						FactID: "cons-npm", ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
						FactKind: correlation.PackageConsumptionFactKind, ObservedAt: now,
						Payload: map[string]any{"package_id": "npm://registry.npmjs.org/axios", "relationship_kind": "consumption", "ecosystem": "npm", "repository_id": "repository:r_13009", "dependency_range": "1.6.0"},
					},
					{
						FactID: "cve-npm", ScopeID: "vuln-intel://osv/npm", GenerationID: "gen-osv",
						FactKind: chain.VulnerabilityCVEFactKind, ObservedAt: now,
						Payload: map[string]any{"cve_id": "CVE-2026-13098", "advisory_id": "CVE-2026-13098"},
					},
					{
						FactID: "ap-npm", ScopeID: "vuln-intel://osv/npm", GenerationID: "gen-osv",
						FactKind: chain.VulnerabilityAffectedPackageFactKind, ObservedAt: now,
						Payload: map[string]any{"cve_id": "CVE-2026-13098", "advisory_id": "CVE-2026-13098", "package_id": "npm://registry.npmjs.org/axios", "ecosystem": "npm", "package_name": "axios", "affected_versions": []any{"1.6.0"}, "fixed_versions": []any{"1.7.0"}},
					},
				},
			},
			activeFiles: []facts.Envelope{{
				FactID: "ts-file-1", ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
				FactKind: factload.FactKindFile, ObservedAt: now,
				Payload: map[string]any{"repo_id": "repository:r_13009", "relative_path": "src/client.ts", "language": "typescript", "parsed_file_data": map[string]any{"language": "typescript", "imports": []any{map[string]any{"source": "axios", "name": "axios", "lang": "typescript"}}}},
			}},
		}
		writer := &recordingSupplyChainImpactWriter{}
		handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}
		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.SubSignals["scope_files_delegated"] != 1 || loader.activeCalls == 0 {
			t.Fatalf("delegated=%v activeCalls=%d, want 1 and >0", res.SubSignals["scope_files_delegated"], loader.activeCalls)
		}
		var gotReach string
		for _, f := range writer.write.Findings {
			if f.CVEID == "CVE-2026-13098" {
				gotReach = f.RuntimeReachability
			}
		}
		if gotReach != finding.JsTSPackageAPIImportEvidence {
			t.Fatalf("CVE-2026-13098 RuntimeReachability = %q, want %q", gotReach, finding.JsTSPackageAPIImportEvidence)
		}
	})
}
