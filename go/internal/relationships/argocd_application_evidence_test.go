// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestDiscoverStructuredArgoCDEvidencePreservesApplicationSourceTupleAlignment(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/multi-source.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applications": []any{
						map[string]any{
							"name":             "multi-source",
							"source_repos":     "https://github.com/myorg/helm-charts.git,https://github.com/myorg/config-repo.git",
							"source_paths":     ",envs/prod",
							"source_revisions": "main,release",
							"source_roots":     ",envs/",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-charts", Aliases: []string{"helm-charts"}},
		{RepoID: "repo-config", Aliases: []string{"config-repo"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 2 {
		t.Fatalf("len(evidence) = %d, want 2: %#v", len(evidence), evidence)
	}

	for _, item := range evidence {
		if item.TargetRepoID == "repo-charts" {
			if _, ok := item.Details["first_party_ref_path"]; ok {
				t.Fatalf("repo-charts must not inherit first_party_ref_path: %#v", item.Details)
			}
			if _, ok := item.Details["first_party_ref_root"]; ok {
				t.Fatalf("repo-charts must not inherit first_party_ref_root: %#v", item.Details)
			}
			if got, want := item.Details["source_revision"], "main"; got != want {
				t.Fatalf("repo-charts source_revision = %#v, want %#v", got, want)
			}
		}
		if item.TargetRepoID == "repo-config" {
			if got, want := item.Details["first_party_ref_path"], "envs/prod"; got != want {
				t.Fatalf("repo-config first_party_ref_path = %#v, want %#v", got, want)
			}
			if got, want := item.Details["first_party_ref_root"], "envs/"; got != want {
				t.Fatalf("repo-config first_party_ref_root = %#v, want %#v", got, want)
			}
			if got, want := item.Details["source_revision"], "release"; got != want {
				t.Fatalf("repo-config source_revision = %#v, want %#v", got, want)
			}
		}
	}
}

// argocd_document_parse.go holds document parsing only: an ArgoCD
// Application/ApplicationSet map in, typed values out. Evidence emission stays
// in argocd_evidence.go.
//
// That seam is the whole reason the split works, and it is the thing that
// stopped holding last time. yaml_iac_evidence.go reached 518 lines against a
// 500-line cap not in one change but by ratcheting — 502 at #5441's merge-base,
// 518 after — because each addition was individually small and nothing said
// where a new function belonged (#5573). A `//nolint:filelength` kept the gate
// quiet, and its stated reason cited an audit section tracking three other
// files (#5539).
//
// Splitting without naming the seam would set up the same ratchet with two
// files instead of one. So this asserts the rule rather than trusting it: no
// function in the parse file returns evidence. A function that needs to build
// an EvidenceFact belongs on the other side of the split.
func TestArgoCDDocumentParseFileEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	// Resolve against this test file's own location rather than the working
	// directory: `go test` runs in the package dir, but a binary built with
	// `go test -c` and run elsewhere would silently find no file and pass.
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed; cannot locate the package directory")
	}
	const name = "argocd_document_parse.go"
	parseSourceFile := filepath.Join(filepath.Dir(thisFile), name)

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, parseSourceFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", parseSourceFile, err)
	}

	// Local names that ARE evidence: `type parsedEvidence = []EvidenceFact` and
	// `type parsedEvidence []EvidenceFact` both put a bare identifier in the
	// result AST, so matching only on "EvidenceFact" would let either through —
	// silently, while this test's comment promises the opposite. Collect them
	// first and treat them as evidence too (#5969 review, codex).
	evidenceAliases := map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if ok && returnsEvidenceFact(ts.Type, nil) {
				evidenceAliases[ts.Name.Name] = true
			}
		}
	}

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Type.Results == nil {
			continue
		}
		for _, result := range fn.Type.Results.List {
			if !returnsEvidenceFact(result.Type, evidenceAliases) {
				continue
			}
			t.Errorf("%s: %s returns evidence; this file parses documents and %s owns emission. "+
				"Putting emission here is how the original file ratcheted past the 500-line cap.",
				parseSourceFile, fn.Name.Name, "argocd_evidence.go")
		}
	}
}

// returnsEvidenceFact reports whether a type is EvidenceFact, a slice or
// pointer to it, or a local name declared in this file as either — those are
// passed in via aliases, because a `type X = []EvidenceFact` puts only the bare
// identifier "X" in a function's result AST.
//
// It still does not chase names declared in OTHER files of the package. That is
// the residual: a helper returning a type aliased elsewhere would pass. Naming
// it here rather than claiming the check is total, because an earlier version
// of this comment promised that a new spelling "should fail this test loudly"
// while the code silently let an alias through — a promise the code did not
// keep is worse than a stated limit.
func returnsEvidenceFact(expr ast.Expr, aliases map[string]bool) bool {
	switch typed := expr.(type) {
	case *ast.ArrayType:
		return returnsEvidenceFact(typed.Elt, aliases)
	case *ast.StarExpr:
		return returnsEvidenceFact(typed.X, aliases)
	case *ast.Ident:
		return typed.Name == "EvidenceFact" || aliases[typed.Name]
	default:
		return false
	}
}

func sortedConfigRepoIDs(refs []ArgoCDGeneratorConfigRef) []string {
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		out = append(out, ref.ConfigRepoID)
	}
	sort.Strings(out)
	return out
}

func TestResolveArgoCDGeneratorConfigReposFromContent(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo:control-plane",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "appset.yaml",
				"content": "kind: ApplicationSet\n" +
					"spec:\n" +
					"  generators:\n" +
					"    - git:\n" +
					"        repoURL: gitops-config\n" +
					"        files:\n" +
					"          - path: apps/*/config.yaml\n" +
					"  template:\n" +
					"    spec:\n" +
					"      source:\n" +
					"        repoURL: '{{.path.basenameNormalized}}'\n",
				"parsed_file_data": map[string]any{
					"argocd_applicationsets": []any{map[string]any{
						"name":                   "platform",
						"generator_source_repos": "gitops-config",
						"generator_source_paths": "apps/*/config.yaml",
						"template_source_repos":  "{{.path.basenameNormalized}}",
					}},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo:control-plane", Aliases: []string{"control-plane"}},
		{RepoID: "repo:gitops-config", Aliases: []string{"gitops-config"}},
	}

	refs := resolveArgoCDGeneratorConfigRepos(t, envelopes, catalog)
	if got, want := sortedConfigRepoIDs(refs), []string{"repo:gitops-config"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("config repo IDs = %v, want %v", got, want)
	}
}

func TestResolveArgoCDGeneratorConfigReposFromStructured(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo:control-plane",
			Payload: map[string]any{
				"relative_path": "appset.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applicationsets": []any{
						map[string]any{
							"name":                   "platform",
							"generator_source_repos": "gitops-config",
							"generator_source_paths": "apps/*/config.yaml",
							"template_source_repos":  "{{.service}}",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo:control-plane", Aliases: []string{"control-plane"}},
		{RepoID: "repo:gitops-config", Aliases: []string{"gitops-config"}},
	}

	refs := resolveArgoCDGeneratorConfigRepos(t, envelopes, catalog)
	if got, want := sortedConfigRepoIDs(refs), []string{"repo:gitops-config"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("config repo IDs = %v, want %v", got, want)
	}
}

func TestResolveArgoCDGeneratorConfigReposIncludesControlRepo(t *testing.T) {
	t.Parallel()

	// A generator repoURL that resolves to the control repo itself must be
	// returned. Discovery renders those files since #7778, and an anchor-scoped
	// load selects the ApplicationSet by its marker without its config files.
	// Each route has its own case: a row with both would hide a skip on either.
	tests := []struct {
		name    string
		payload map[string]any
	}{
		{
			name: "content row",
			payload: map[string]any{
				"repo_id":       "repo:control-plane",
				"artifact_type": "argocd",
				"relative_path": "appset.yaml",
				"content": "kind: ApplicationSet\n" +
					"spec:\n" +
					"  generators:\n" +
					"    - git:\n" +
					"        repoURL: control-plane\n" +
					"        files:\n" +
					"          - path: apps/*/config.yaml\n" +
					"  template:\n" +
					"    spec:\n" +
					"      source:\n" +
					"        repoURL: '{{.path.basenameNormalized}}'\n",
				"parsed_file_data": map[string]any{
					"argocd_applicationsets": []any{map[string]any{
						"generator_source_repos": "control-plane",
						"generator_source_paths": "apps/*/config.yaml",
					}},
				},
			},
		},
		{
			name: "file row with no content",
			payload: map[string]any{
				"repo_id":       "repo:control-plane",
				"relative_path": "appset.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applicationsets": []any{map[string]any{
						"name":                   "platform",
						"generator_source_repos": "control-plane",
						"generator_source_paths": "apps/*/config.yaml",
						"template_source_repos":  "{{.service}}",
					}},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{{ScopeID: "repo:control-plane", Payload: tt.payload}}
			catalog := []CatalogEntry{
				{RepoID: "repo:control-plane", Aliases: []string{"control-plane"}},
			}

			got := sortedConfigRepoIDs(resolveArgoCDGeneratorConfigRepos(t, envelopes, catalog))
			if want := []string{"repo:control-plane"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("config repo IDs = %v, want %v", got, want)
			}
		})
	}
}

func TestResolveArgoCDGeneratorConfigReposIgnoresNonApplicationSets(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo:app",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       `app_repo = "gitops-config"`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo:gitops-config", Aliases: []string{"gitops-config"}},
	}

	if refs := resolveArgoCDGeneratorConfigRepos(t, envelopes, catalog); len(refs) != 0 {
		t.Fatalf("expected no config repos for non-ApplicationSet fact, got %v", sortedConfigRepoIDs(refs))
	}
}

func TestResolveArgoCDGeneratorConfigReposEmptyInputs(t *testing.T) {
	t.Parallel()

	if refs := resolveArgoCDGeneratorConfigRepos(t, nil, nil); refs != nil {
		t.Fatalf("expected nil for empty inputs, got %v", refs)
	}
}

// argoCDExternalConfigCorpus builds the corpus that exercises the codex P2
// under-select: a control-plane ApplicationSet whose git generator targets an
// EXTERNAL config repo, the external config file whose param synthesizes the
// deploy repoURL, and the catalog entries. The deploy edge is only discoverable
// when the external config file is present in the envelopes DiscoverEvidence
// sees, because argocdEvaluatedTemplateSources renders the deploy repoURL from
// the config file's params.
func argoCDExternalConfigCorpus() (
	appSet facts.Envelope,
	externalConfig facts.Envelope,
	catalog []CatalogEntry,
) {
	appSet = facts.Envelope{
		FactID:  "fact-appset",
		ScopeID: "repo:control-plane",
		Payload: map[string]any{
			"repo_id":       "repo:control-plane",
			"artifact_type": "argocd",
			"relative_path": "appset.yaml",
			"content": "kind: ApplicationSet\n" +
				"spec:\n" +
				"  generators:\n" +
				"    - git:\n" +
				"        repoURL: gitops-config\n" +
				"        files:\n" +
				"          - path: apps/*/config.yaml\n" +
				"  template:\n" +
				"    spec:\n" +
				"      source:\n" +
				"        repoURL: '{{.team}}-{{.service}}'\n",
			"parsed_file_data": map[string]any{
				"argocd_applicationsets": []any{map[string]any{
					"name":                   "platform",
					"generator_source_repos": "gitops-config",
					"generator_source_paths": "apps/*/config.yaml",
					"template_source_repos":  "{{.team}}-{{.service}}",
					"template_sources": []any{
						map[string]any{"repo_url": "{{.team}}-{{.service}}"},
					},
				}},
			},
		},
	}
	// The deploy repoURL "payments-api" is SYNTHESIZED from team + service. It
	// appears verbatim in NEITHER the ApplicationSet payload NOR this config file,
	// so neither the payments-api alias anchor nor the ArgoCD markers select this
	// file. This is the genuine under-select the two-phase load must repair.
	externalConfig = facts.Envelope{
		FactID:  "fact-config",
		ScopeID: "repo:gitops-config",
		Payload: map[string]any{
			"repo_id":       "repo:gitops-config",
			"relative_path": "apps/payments/config.yaml",
			"content":       "team: payments\nservice: api\n",
			"parsed_file_data": map[string]any{
				"config_params": map[string]any{"team": "payments", "service": "api"},
			},
		},
	}
	catalog = []CatalogEntry{
		{RepoID: "repo:control-plane", Aliases: []string{"control-plane"}},
		{RepoID: "repo:gitops-config", Aliases: []string{"gitops-config"}},
		{RepoID: "repo:payments", Aliases: []string{"payments-api"}},
	}
	return appSet, externalConfig, catalog
}

// TestArgoCDExternalConfigEdgeNeedsConfigFile pins the premise of the two-phase
// fix: with the external config file present DiscoverEvidence finds the deploy
// edge, and without it the edge is lost. If this ever stops holding the
// under-select risk is gone and the second load phase can be revisited.
func TestArgoCDExternalConfigEdgeNeedsConfigFile(t *testing.T) {
	t.Parallel()

	appSet, externalConfig, catalog := argoCDExternalConfigCorpus()

	withConfig := DedupeEvidenceFacts(discoverEvidence(t, []facts.Envelope{appSet, externalConfig}, catalog))
	withoutConfig := DedupeEvidenceFacts(discoverEvidence(t, []facts.Envelope{appSet}, catalog))

	if !hasDeploySourceEdge(withConfig, "repo:payments") {
		t.Fatalf("expected deploy edge to repo:payments with config file, got %v", canonicalEvidence(withConfig))
	}
	if hasDeploySourceEdge(withoutConfig, "repo:payments") {
		t.Fatalf("expected NO deploy edge to repo:payments without config file, got %v", canonicalEvidence(withoutConfig))
	}
}

// TestTwoPhaseScopedLoadIncludesExternalArgoCDConfig is the central correctness
// gate for the codex P2 fix: the two-phase scoped fact load (marker-selected
// ApplicationSet facts + ResolveArgoCDGeneratorConfigRepos-driven external config
// files) discovers the same evidence as the full corpus, while a single-phase
// load that stops at the marker-selected ApplicationSet drops the deploy edge.
func TestTwoPhaseScopedLoadIncludesExternalArgoCDConfig(t *testing.T) {
	t.Parallel()

	appSet, externalConfig, catalog := argoCDExternalConfigCorpus()
	fullCorpus := []facts.Envelope{appSet, externalConfig}

	// The new deploy repo is repo:payments; scope the catalog to it like the
	// per-commit backfill does.
	scopedCatalog := []CatalogEntry{{RepoID: "repo:payments", Aliases: []string{"payments-api"}}}

	// Phase one: the marker anchors select the ApplicationSet but NOT the external
	// config file (its payload contains neither the payments-api alias nor an
	// ArgoCD marker).
	markerAnchors := UnconditionalPayloadMarkers()
	var phaseOne []facts.Envelope
	for _, envelope := range fullCorpus {
		if payloadMatchesAnchorsSim(t, envelope, append(CatalogPayloadAnchors(scopedCatalog), markerAnchors...)) {
			phaseOne = append(phaseOne, envelope)
		}
	}
	if containsFactID(phaseOne, "fact-config") {
		t.Fatal("precondition failed: external config file should NOT be selected by phase-one anchors")
	}
	if !containsFactID(phaseOne, "fact-appset") {
		t.Fatal("precondition failed: ApplicationSet should be selected by the ArgoCD marker")
	}

	// Phase two: resolve the external config repos the loaded ApplicationSets
	// target (against the full catalog) and add their generator-path config files.
	configRefs := resolveArgoCDGeneratorConfigRepos(t, phaseOne, catalog)
	configRepoIDs := make(map[string]struct{}, len(configRefs))
	for _, ref := range configRefs {
		configRepoIDs[ref.ConfigRepoID] = struct{}{}
	}
	var phaseTwo []facts.Envelope
	for _, envelope := range fullCorpus {
		if _, ok := configRepoIDs[sourceRepositoryIDFromEnvelope(envelope)]; ok {
			phaseTwo = append(phaseTwo, envelope)
		}
	}
	scopedLoad := mergeEnvelopesByFactID(phaseOne, phaseTwo)

	// The scoped catalog must also include the ArgoCD config repos so the deploy
	// edge can resolve the intermediate config repoURL, mirroring
	// backfillScopedCatalog. Without the config repo entry the ApplicationSet
	// discovery loop is skipped and the deploy edge is never emitted.
	scopedCatalogWithConfig := append([]CatalogEntry(nil), scopedCatalog...)
	for repoID := range configRepoIDs {
		for _, entry := range catalog {
			if entry.RepoID == repoID {
				scopedCatalogWithConfig = append(scopedCatalogWithConfig, entry)
			}
		}
	}

	// Even with the config repo in the catalog, a single-phase load (ApplicationSet
	// without the external config FILE) still drops the edge — the config file's
	// params are required to synthesize the deploy repoURL. This isolates the loss
	// to the missing config file, which phase two repairs.
	singlePhase := DedupeEvidenceFacts(discoverEvidence(t, phaseOne, scopedCatalogWithConfig))
	if hasDeploySourceEdge(singlePhase, "repo:payments") {
		t.Fatal("single-phase load unexpectedly found the deploy edge; corpus does not exercise the under-select")
	}

	fullEvidence := DedupeEvidenceFacts(discoverEvidence(t, fullCorpus, scopedCatalogWithConfig))
	scopedEvidence := DedupeEvidenceFacts(discoverEvidence(t, scopedLoad, scopedCatalogWithConfig))

	if !hasDeploySourceEdge(scopedEvidence, "repo:payments") {
		t.Fatalf("two-phase scoped load missing the deploy edge, got %v", canonicalEvidence(scopedEvidence))
	}
	if !reflect.DeepEqual(canonicalEvidence(fullEvidence), canonicalEvidence(scopedEvidence)) {
		t.Fatalf("two-phase scoped evidence != full evidence\nfull:   %v\nscoped: %v",
			canonicalEvidence(fullEvidence), canonicalEvidence(scopedEvidence))
	}
}

func hasDeploySourceEdge(evidence []EvidenceFact, sourceRepoID string) bool {
	for _, fact := range evidence {
		if fact.SourceRepoID == sourceRepoID &&
			fact.EvidenceKind == EvidenceKindArgoCDApplicationSetDeploySource {
			return true
		}
	}
	return false
}

func containsFactID(envelopes []facts.Envelope, factID string) bool {
	for _, envelope := range envelopes {
		if envelope.FactID == factID {
			return true
		}
	}
	return false
}

// mergeEnvelopesByFactID mirrors the postgres mergeRelationshipFacts dedupe so
// the pure-Go equality test reproduces the two-phase merge.
func mergeEnvelopesByFactID(primary, secondary []facts.Envelope) []facts.Envelope {
	seen := make(map[string]struct{}, len(primary))
	for _, envelope := range primary {
		if envelope.FactID != "" {
			seen[envelope.FactID] = struct{}{}
		}
	}
	merged := append([]facts.Envelope(nil), primary...)
	for _, envelope := range secondary {
		if envelope.FactID != "" {
			if _, ok := seen[envelope.FactID]; ok {
				continue
			}
			seen[envelope.FactID] = struct{}{}
		}
		merged = append(merged, envelope)
	}
	return merged
}

// readArgoCDComprehensiveFixture reads one file of the public synthetic
// tests/fixtures/ecosystems/argocd_comprehensive fixture from disk.
func readArgoCDComprehensiveFixture(t *testing.T, parts ...string) string {
	t.Helper()
	path := filepath.Join(append(
		[]string{"..", "..", "..", "tests", "fixtures", "ecosystems", "argocd_comprehensive"},
		parts...,
	)...)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return string(content)
}

// TestArgoCDSelfConfigServiceFixtureEmitsControlToServiceDeploysFrom loads the
// real-world #7767 shape from disk: an ApplicationSet in a control repository
// whose git generator reads config from a service repository that names itself
// in its own config.yaml, with an OCI Helm chart and a values reference of
// {{ .git.repoURL }}. The service repository must be recorded as a DEPLOYS_FROM
// from the control repository, with its platform, and never as a self-loop.
func TestArgoCDSelfConfigServiceFixtureEmitsControlToServiceDeploysFrom(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "applicationsets/self-config-service.yaml",
				"content":       readArgoCDComprehensiveFixture(t, "applicationsets", "self-config-service.yaml"),
			},
		},
		{
			ScopeID: "repo-payments",
			Payload: map[string]any{
				"artifact_type": "yaml",
				"relative_path": "argocd/payments/overlays/prod/config.yaml",
				"content": readArgoCDComprehensiveFixture(t,
					"self-config-service", "argocd", "payments", "overlays", "prod", "config.yaml"),
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-gitops", Aliases: []string{"gitops-repo"}},
	}

	evidence, stats := discoverEvidenceWithStats(t, envelopes, catalog)

	discovery := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery)
	if len(discovery) != 1 || discovery[0].SourceRepoID != "repo-gitops" || discovery[0].TargetRepoID != "repo-payments" {
		t.Fatalf("discovery = %#v, want one repo-gitops -> repo-payments", discovery)
	}
	if got := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource); len(got) != 0 {
		t.Fatalf("deploy-source = %#v, want none (it would be a self-loop)", got)
	}
	template := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource)
	if len(template) != 1 || template[0].RelationshipType != RelDeploysFrom ||
		template[0].SourceRepoID != "repo-gitops" || template[0].TargetRepoID != "repo-payments" ||
		template[0].Confidence != 0.95 {
		t.Fatalf("template-source = %#v, want one DEPLOYS_FROM repo-gitops -> repo-payments at 0.95", template)
	}
	platform := evidenceOfKind(evidence, EvidenceKindArgoCDDestinationPlatform)
	if len(platform) != 1 || platform[0].SourceRepoID != "repo-payments" ||
		platform[0].TargetEntityID != "platform:kubernetes:none:server/kubernetes.default.svc:none:none" {
		t.Fatalf("platform = %#v, want one RUNS_ON repo-payments -> kubernetes.default.svc", platform)
	}
	for _, fact := range evidence {
		if fact.SourceRepoID != "" && fact.SourceRepoID == fact.TargetRepoID {
			t.Fatalf("self-loop evidence %s %s -> %s", fact.EvidenceKind, fact.SourceRepoID, fact.TargetRepoID)
		}
	}
	if want := (ApplicationSetTemplateSourceStats{SelfReference: 1}); stats.ApplicationSetTemplateSource != want {
		t.Fatalf("stats = %+v, want %+v", stats.ApplicationSetTemplateSource, want)
	}
}

func TestDiscoverArgoCDApplicationDestinationPlatformEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{{
		ScopeID: "repo-gitops",
		Payload: map[string]any{
			"artifact_type": "argocd",
			"relative_path": "apps/payments.yaml",
			"content": `apiVersion: argoproj.io/v1alpha1
kind: Application
spec:
  destination:
    name: prod-cluster
    namespace: payments
  source:
    repoURL: https://github.com/myorg/payments-service.git
`,
		},
	}}
	catalog := []CatalogEntry{{RepoID: "repo-payments", Aliases: []string{"payments-service"}}}

	evidence := discoverEvidence(t, envelopes, catalog)
	fact, ok := findEvidenceByKind(evidence, EvidenceKindArgoCDDestinationPlatform)
	if !ok {
		t.Fatal("missing ARGOCD_DESTINATION_PLATFORM evidence")
	}
	if fact.RelationshipType != RelRunsOn {
		t.Fatalf("relationship type = %q, want %q", fact.RelationshipType, RelRunsOn)
	}
	if fact.SourceRepoID != "repo-payments" {
		t.Fatalf("source repo = %q, want repo-payments", fact.SourceRepoID)
	}
	if !strings.Contains(fact.TargetEntityID, "prod-cluster") {
		t.Fatalf("target entity = %q, want platform id containing prod-cluster", fact.TargetEntityID)
	}
}

func TestDiscoverArgoCDApplicationSetDestinationPlatformEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{{
		ScopeID: "repo-gitops",
		Payload: map[string]any{
			"artifact_type": "argocd",
			"relative_path": "apps/applicationset.yaml",
			"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/payments-config.git
        files:
          - path: argocd/*/config.yaml
  template:
    spec:
      destination:
        server: https://kubernetes.default.svc
        namespace: payments
      source:
        repoURL: https://github.com/myorg/payments-service.git
`,
		},
	}}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"payments-config"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	fact, ok := findEvidenceByKind(evidence, EvidenceKindArgoCDDestinationPlatform)
	if !ok {
		t.Fatal("missing ARGOCD_DESTINATION_PLATFORM evidence")
	}
	if fact.RelationshipType != RelRunsOn {
		t.Fatalf("relationship type = %q, want %q", fact.RelationshipType, RelRunsOn)
	}
	if fact.SourceRepoID != "repo-payments" {
		t.Fatalf("source repo = %q, want repo-payments", fact.SourceRepoID)
	}
	if !strings.Contains(fact.TargetEntityID, "kubernetes.default.svc") {
		t.Fatalf("target entity = %q, want platform id containing kubernetes.default.svc", fact.TargetEntityID)
	}
}

func TestDiscoverArgoCDApplicationSetSkipsTemplatedDestinationPlatform(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/applicationset.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/platform-config.git
        files:
          - path: services/*/config.yaml
  template:
    spec:
      source:
        repoURL: https://github.com/myorg/payments-service.git
      destination:
        server: "{{.server}}"
        namespace: "{{.namespace}}"
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"platform-config"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if _, ok := findEvidenceByKind(evidence, EvidenceKindArgoCDDestinationPlatform); ok {
		t.Fatalf("unexpected templated destination platform evidence: %#v", evidence)
	}
}

func findEvidenceByKind(evidence []EvidenceFact, want EvidenceKind) (EvidenceFact, bool) {
	for _, fact := range evidence {
		if fact.EvidenceKind == want {
			return fact, true
		}
	}
	return EvidenceFact{}, false
}

// appSetConfigRepoCatalog holds the repositories the fixtures below use:
// repo-app is a service repository that also holds its own per-environment
// config, repo-other is a second service repository, repo-central is a shared
// config repository, and repo-gitops holds the ApplicationSet (the control
// repository).
var appSetConfigRepoCatalog = []CatalogEntry{
	{RepoID: "repo-app", Aliases: []string{"app-repo"}},
	{RepoID: "repo-other", Aliases: []string{"other-service"}},
	{RepoID: "repo-central", Aliases: []string{"central-config"}},
	{RepoID: "repo-gitops", Aliases: []string{"gitops-repo"}},
}

// appSetConfigRepoSet builds an ApplicationSet in repo-gitops whose git file
// generator reads config from generatorRepo. The Helm source is an OCI chart
// (the registry host matches no catalog repository) and the values reference is
// {{ .git.repoURL }}, read from each config.yaml. destination is the literal
// destination block ("" for none).
func appSetConfigRepoSet(generatorRepo, destination string) facts.Envelope {
	return facts.Envelope{
		ScopeID: "repo-gitops",
		Payload: map[string]any{
			"artifact_type": "argocd",
			"relative_path": "applicationsets/svc.yaml",
			"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/` + generatorRepo + `
        files:
          - path: "argocd/svc/overlays/*/config.yaml"
  template:
    spec:
` + destination + `      sources:
        - repoURL: "{{ .helm.repoURL }}"
          chart: "{{ .helm.chart }}"
        - repoURL: "{{ .git.repoURL }}"
          ref: values
`,
		},
	}
}

// appSetConfigRepoConfig is a per-environment config.yaml in scope whose values
// reference names gitRepo.
func appSetConfigRepoConfig(scope, overlay, gitRepo string) facts.Envelope {
	return facts.Envelope{
		ScopeID: scope,
		Payload: map[string]any{
			"artifact_type": "yaml",
			"relative_path": "argocd/svc/overlays/" + overlay + "/config.yaml",
			"content": `helm:
  repoURL: registry.example.invalid
  chart: charts/svc
git:
  repoURL: https://github.com/myorg/` + gitRepo + `
`,
		},
	}
}

const appSetLiteralDestination = `      destination:
        server: https://kubernetes.default.svc
        namespace: svc
`

const appSetTemplatedDestination = `      destination:
        server: "{{ .server }}"
        namespace: "{{ .namespace }}"
`

// evidenceOfKind returns every fact of kind.
func evidenceOfKind(evidence []EvidenceFact, kind EvidenceKind) []EvidenceFact {
	var out []EvidenceFact
	for _, fact := range evidence {
		if fact.EvidenceKind == kind {
			out = append(out, fact)
		}
	}
	return out
}

// TestApplicationSetOtherServiceRepoEmitsDeploySource guards the working shape:
// the config file names a service repository that is not the config repository
// and the OCI chart does not block the edge.
func TestApplicationSetOtherServiceRepoEmitsDeploySource(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("central-config", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-central", "prod", "other-service"),
	}, appSetConfigRepoCatalog)

	deploy := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource)
	if len(deploy) != 1 {
		t.Fatalf("deploy-source evidence = %d, want 1: %#v", len(deploy), deploy)
	}
	if deploy[0].SourceRepoID != "repo-other" || deploy[0].TargetRepoID != "repo-central" {
		t.Fatalf("deploy source %s -> %s, want repo-other -> repo-central", deploy[0].SourceRepoID, deploy[0].TargetRepoID)
	}
	platform := evidenceOfKind(evidence, EvidenceKindArgoCDDestinationPlatform)
	if len(platform) != 1 || platform[0].SourceRepoID != "repo-other" {
		t.Fatalf("platform evidence = %#v, want one fact for repo-other", platform)
	}
	if got := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource); len(got) != 0 {
		t.Fatalf("template-source evidence for a distinct service repo = %#v, want none", got)
	}
}

// TestApplicationSetSelfReferenceKeepsDiscoveryAndEmitsNoSelfLoop guards the
// reason the skip exists: the config repository names itself, and no evidence
// may run from a repository to itself.
func TestApplicationSetSelfReferenceKeepsDiscoveryAndEmitsNoSelfLoop(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("app-repo", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
	}, appSetConfigRepoCatalog)

	discovery := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery)
	if len(discovery) != 1 || discovery[0].SourceRepoID != "repo-gitops" || discovery[0].TargetRepoID != "repo-app" {
		t.Fatalf("discovery evidence = %#v, want repo-gitops -> repo-app", discovery)
	}
	for _, fact := range evidence {
		if fact.SourceRepoID != "" && fact.SourceRepoID == fact.TargetRepoID {
			t.Fatalf("self-loop evidence %s %s -> %s", fact.EvidenceKind, fact.SourceRepoID, fact.TargetRepoID)
		}
	}
}

// TestApplicationSetControlRepoAsTemplateSourceEmitsNothing guards the second
// half of the skip: a template source that is the control repository is
// ignored, with and without the self-reference.
func TestApplicationSetControlRepoAsTemplateSourceEmitsNothing(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("central-config", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-central", "prod", "gitops-repo"),
	}, appSetConfigRepoCatalog)

	if deploy := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource); len(deploy) != 0 {
		t.Fatalf("deploy-source evidence for the control repo = %#v, want none", deploy)
	}
	if platform := evidenceOfKind(evidence, EvidenceKindArgoCDDestinationPlatform); len(platform) != 0 {
		t.Fatalf("platform evidence for the control repo = %#v, want none", platform)
	}
	if got := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource); len(got) != 0 {
		t.Fatalf("template-source evidence for the control repo = %#v, want none", got)
	}
}

// TestApplicationSetConfigOnlyRepoGetsNoDeployOrPlatformEvidence guards the
// accuracy risk of any fix: a repository that is only a config repository, and
// is not named as a template source, must not look deployed.
func TestApplicationSetConfigOnlyRepoGetsNoDeployOrPlatformEvidence(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("central-config", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-central", "prod", "other-service"),
	}, appSetConfigRepoCatalog)

	for _, fact := range evidence {
		if fact.EvidenceKind == EvidenceKindArgoCDApplicationSetDiscovery {
			continue
		}
		if fact.SourceRepoID == "repo-central" {
			t.Fatalf("config-only repo is the source of %s evidence: %#v", fact.EvidenceKind, fact)
		}
	}
}

// TestApplicationSetSelfReferenceTemplatedDestinationStaysSkipped guards that
// a templated destination never becomes platform evidence, in the self-reference
// shape too.
func TestApplicationSetSelfReferenceTemplatedDestinationStaysSkipped(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("app-repo", appSetTemplatedDestination),
		appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
	}, appSetConfigRepoCatalog)

	if platform := evidenceOfKind(evidence, EvidenceKindArgoCDDestinationPlatform); len(platform) != 0 {
		t.Fatalf("templated destination produced platform evidence: %#v", platform)
	}
}

// wantSelfReferenceFacts asserts the facts a self-referencing ApplicationSet
// (control repo-gitops, config repo and template source both repo-app) must
// produce. wantPlatform is the expected count of destination-platform facts.
func wantSelfReferenceFacts(t *testing.T, evidence []EvidenceFact, wantPlatform int) {
	t.Helper()

	discovery := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery)
	if len(discovery) != 1 || discovery[0].SourceRepoID != "repo-gitops" || discovery[0].TargetRepoID != "repo-app" {
		t.Fatalf("discovery evidence = %#v, want one repo-gitops -> repo-app", discovery)
	}
	if deploy := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource); len(deploy) != 0 {
		t.Fatalf("deploy-source evidence = %#v, want none (it would be a self-loop)", deploy)
	}
	template := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource)
	if len(template) != 1 {
		t.Fatalf("template-source evidence = %d, want 1: %#v", len(template), template)
	}
	fact := template[0]
	if fact.RelationshipType != RelDeploysFrom || fact.SourceRepoID != "repo-gitops" || fact.TargetRepoID != "repo-app" {
		t.Fatalf("template source = %s %s -> %s, want DEPLOYS_FROM repo-gitops -> repo-app",
			fact.RelationshipType, fact.SourceRepoID, fact.TargetRepoID)
	}
	want := DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindArgoCDApplicationSetTemplateSource)
	if fact.Confidence != want || fact.Confidence != 0.95 {
		t.Fatalf("template source confidence = %v, registry = %v, want 0.95", fact.Confidence, want)
	}
	if got := fact.Details["control_plane_repo_id"]; got != "repo-gitops" {
		t.Fatalf("control_plane_repo_id = %#v, want repo-gitops", got)
	}
	if got := fact.Details["config_repo_id"]; got != "repo-app" {
		t.Fatalf("config_repo_id = %#v, want repo-app", got)
	}
	if got := fact.Details["path"]; got != "applicationsets/svc.yaml" {
		t.Fatalf("path = %#v, want applicationsets/svc.yaml", got)
	}
	for key, want := range map[string]any{
		"deploy_repo_url": "https://github.com/myorg/app-repo",
		"discovery_path":  "argocd/svc/overlays/*/config.yaml",
		"matched_alias":   "app-repo",
		"extractor":       "argocd",
		"self_reference":  true,
	} {
		if got := fact.Details[key]; got != want {
			t.Fatalf("Details[%q] = %#v, want %#v", key, got, want)
		}
	}

	platform := evidenceOfKind(evidence, EvidenceKindArgoCDDestinationPlatform)
	if len(platform) != wantPlatform {
		t.Fatalf("platform evidence = %d, want %d: %#v", len(platform), wantPlatform, platform)
	}
	for _, p := range platform {
		if p.RelationshipType != RelRunsOn || p.SourceRepoID != "repo-app" ||
			p.TargetEntityID != "platform:kubernetes:none:server/kubernetes.default.svc:none:none" {
			t.Fatalf("platform fact = %#v, want RUNS_ON repo-app -> the default kubernetes platform", p)
		}
	}
	for _, f := range evidence {
		if f.SourceRepoID != "" && f.SourceRepoID == f.TargetRepoID {
			t.Fatalf("self-loop evidence %s %s -> %s", f.EvidenceKind, f.SourceRepoID, f.TargetRepoID)
		}
	}
}

// TestApplicationSetSelfReferenceEmitsControlToDeployedDeploysFrom is the
// #7767 fix: the config repository is also the template source, so the
// deployed repository is recorded as a DEPLOYS_FROM from the control
// repository and its platform is kept.
func TestApplicationSetSelfReferenceEmitsControlToDeployedDeploysFrom(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("app-repo", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
	}, appSetConfigRepoCatalog)

	wantSelfReferenceFacts(t, evidence, 1)
}

// TestApplicationSetSelfReferenceManyOverlaysDeduplicates guards that several
// overlays naming the same repository collapse to one fact per ApplicationSet
// file.
func TestApplicationSetSelfReferenceManyOverlaysDeduplicates(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("app-repo", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
		appSetConfigRepoConfig("repo-app", "staging", "app-repo"),
	}, appSetConfigRepoCatalog)

	wantSelfReferenceFacts(t, evidence, 1)
}

// TestApplicationSetSelfReferenceTemplatedDestinationStillDeploysFrom guards
// that the DEPLOYS_FROM edge does not depend on the destination.
func TestApplicationSetSelfReferenceTemplatedDestinationStillDeploysFrom(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("app-repo", appSetTemplatedDestination),
		appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
	}, appSetConfigRepoCatalog)

	wantSelfReferenceFacts(t, evidence, 0)
}

// TestApplicationSetSelfReferenceStructuredPathMatchesYAMLPath runs the
// self-reference through the parsed_file_data path and expects the same facts.
func TestApplicationSetSelfReferenceStructuredPathMatchesYAMLPath(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{{
		ScopeID: "repo-gitops",
		Payload: map[string]any{
			"artifact_type": "argocd",
			"relative_path": "applicationsets/svc.yaml",
			"parsed_file_data": map[string]any{
				"argocd_applicationsets": []any{
					map[string]any{
						"name":                   "svc",
						"generator_source_repos": "https://github.com/myorg/app-repo",
						"generator_source_paths": "argocd/svc/overlays/*/config.yaml",
						"template_source_repos":  "https://github.com/myorg/app-repo",
						"template_source_paths":  "deploy",
						"dest_server":            "https://kubernetes.default.svc",
						"dest_namespace":         "svc",
					},
				},
			},
		},
	}}, appSetConfigRepoCatalog)

	wantSelfReferenceFacts(t, evidence, 1)

	// The structured path also stamps the first-party ref details that the
	// YAML path does not carry.
	fact := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource)[0]
	for key, want := range map[string]any{
		"first_party_ref_kind":       "argocd_applicationset_template_source",
		"first_party_ref_path":       "deploy",
		"argocd_applicationset_name": "svc",
	} {
		if got := fact.Details[key]; got != want {
			t.Fatalf("structured Details[%q] = %#v, want %#v", key, got, want)
		}
	}
}

// TestApplicationSetSelfReferenceResolvesToOneDeploysFrom runs the evidence
// through Resolve and expects one DEPLOYS_FROM control -> deployed edge that
// carries the new evidence kind, and one RUNS_ON.
func TestApplicationSetSelfReferenceResolvesToOneDeploysFrom(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("app-repo", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
	}, appSetConfigRepoCatalog)

	_, resolved := Resolve(evidence, nil, 0)

	var deploys, runsOn int
	for _, relationship := range resolved {
		switch relationship.RelationshipType {
		case RelDeploysFrom:
			deploys++
			if relationship.SourceRepoID != "repo-gitops" || relationship.TargetRepoID != "repo-app" {
				t.Fatalf("DEPLOYS_FROM %s -> %s, want repo-gitops -> repo-app",
					relationship.SourceRepoID, relationship.TargetRepoID)
			}
			kinds, _ := relationship.Details["evidence_kinds"].([]string)
			if len(kinds) != 1 || kinds[0] != string(EvidenceKindArgoCDApplicationSetTemplateSource) {
				t.Fatalf("evidence_kinds = %#v, want [%s]", relationship.Details["evidence_kinds"],
					EvidenceKindArgoCDApplicationSetTemplateSource)
			}
		case RelRunsOn:
			runsOn++
		}
	}
	if deploys != 1 || runsOn != 1 {
		t.Fatalf("resolved DEPLOYS_FROM = %d, RUNS_ON = %d, want 1 and 1: %#v", deploys, runsOn, resolved)
	}
}

// wantControlConfigFacts asserts the facts an ApplicationSet whose git
// generator reads config from the control repository itself (issue #7778: G
// is C, template source is a third repository D) must produce: no discovery
// fact (control -> control would be a self-loop), one control-to-deployed
// template-source DEPLOYS_FROM at 0.95 whose Details name the control
// repository as the config repository and carry no self_reference flag, and
// wantPlatform destination-platform facts. stats is the
// DiscoverEvidenceWithStats tally for the same input.
func wantControlConfigFacts(t *testing.T, evidence []EvidenceFact, stats DiscoveryStats, wantPlatform int, wantStats ApplicationSetTemplateSourceStats) {
	t.Helper()

	if discovery := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery); len(discovery) != 0 {
		t.Fatalf("discovery evidence = %#v, want none (control -> control would be a self-loop)", discovery)
	}
	if deploy := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource); len(deploy) != 0 {
		t.Fatalf("deploy-source evidence = %#v, want none (the edge runs control -> deployed)", deploy)
	}
	template := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource)
	if len(template) != 1 {
		t.Fatalf("template-source evidence = %d, want 1: %#v", len(template), template)
	}
	fact := template[0]
	if fact.RelationshipType != RelDeploysFrom || fact.SourceRepoID != "repo-gitops" || fact.TargetRepoID != "repo-other" {
		t.Fatalf("template source = %s %s -> %s, want DEPLOYS_FROM repo-gitops -> repo-other",
			fact.RelationshipType, fact.SourceRepoID, fact.TargetRepoID)
	}
	want := DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindArgoCDApplicationSetTemplateSource)
	if fact.Confidence != want || fact.Confidence != 0.95 {
		t.Fatalf("template source confidence = %v, registry = %v, want 0.95", fact.Confidence, want)
	}
	if got := fact.Details["control_plane_repo_id"]; got != "repo-gitops" {
		t.Fatalf("control_plane_repo_id = %#v, want repo-gitops", got)
	}
	if got := fact.Details["config_repo_id"]; got != "repo-gitops" {
		t.Fatalf("config_repo_id = %#v, want repo-gitops", got)
	}
	if _, ok := fact.Details["self_reference"]; ok {
		t.Fatalf("self_reference = %#v, want absent (the template source is not the generator's config repository)", fact.Details["self_reference"])
	}
	for key, want := range map[string]any{
		"deploy_repo_url": "https://github.com/myorg/other-service",
		"discovery_path":  "argocd/svc/overlays/*/config.yaml",
		"matched_alias":   "other-service",
		"extractor":       "argocd",
		"path":            "applicationsets/svc.yaml",
	} {
		if got := fact.Details[key]; got != want {
			t.Fatalf("Details[%q] = %#v, want %#v", key, got, want)
		}
	}

	platform := evidenceOfKind(evidence, EvidenceKindArgoCDDestinationPlatform)
	if len(platform) != wantPlatform {
		t.Fatalf("platform evidence = %d, want %d: %#v", len(platform), wantPlatform, platform)
	}
	for _, p := range platform {
		if p.RelationshipType != RelRunsOn || p.SourceRepoID != "repo-other" ||
			p.TargetEntityID != "platform:kubernetes:none:server/kubernetes.default.svc:none:none" {
			t.Fatalf("platform fact = %#v, want RUNS_ON repo-other -> the default kubernetes platform", p)
		}
	}
	for _, f := range evidence {
		if f.SourceRepoID != "" && f.SourceRepoID == f.TargetRepoID {
			t.Fatalf("self-loop evidence %s %s -> %s", f.EvidenceKind, f.SourceRepoID, f.TargetRepoID)
		}
	}
	if stats.ApplicationSetTemplateSource != wantStats {
		t.Fatalf("stats = %+v, want %+v", stats.ApplicationSetTemplateSource, wantStats)
	}
}

// TestApplicationSetControlConfigEmitsControlToDeployedDeploysFrom is the
// #7778 fix: the generator reads config from the control repository itself,
// so the deployed repository is recorded as a DEPLOYS_FROM from the control
// repository and its platform is kept, with no discovery self-loop.
func TestApplicationSetControlConfigEmitsControlToDeployedDeploysFrom(t *testing.T) {
	t.Parallel()
	evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{
		appSetConfigRepoSet("gitops-repo", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-gitops", "prod", "other-service"),
	}, appSetConfigRepoCatalog)

	wantControlConfigFacts(t, evidence, stats, 1, ApplicationSetTemplateSourceStats{ControlConfig: 1})
}

// TestApplicationSetControlConfigTemplatedDestinationStillDeploysFrom guards
// that the DEPLOYS_FROM edge does not depend on the destination.
func TestApplicationSetControlConfigTemplatedDestinationStillDeploysFrom(t *testing.T) {
	t.Parallel()
	evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{
		appSetConfigRepoSet("gitops-repo", appSetTemplatedDestination),
		appSetConfigRepoConfig("repo-gitops", "prod", "other-service"),
	}, appSetConfigRepoCatalog)

	wantControlConfigFacts(t, evidence, stats, 0, ApplicationSetTemplateSourceStats{ControlConfig: 1, SkippedTemplatedDestination: 1})
}

// TestApplicationSetControlConfigFirstAppSetKeepsDetails pins the multi-
// ApplicationSet corner from the #7778 review: two control-config
// ApplicationSets in one file naming the same template source emit one
// template-source fact (seen-keyed), and it keeps the first ApplicationSet's
// first-party details — a later ApplicationSet never restamps an earlier fact.
func TestApplicationSetControlConfigFirstAppSetKeepsDetails(t *testing.T) {
	t.Parallel()
	appSet := func(name string) map[string]any {
		return map[string]any{
			"name":                   name,
			"generator_source_repos": "https://github.com/myorg/gitops-repo",
			"generator_source_paths": "argocd/svc/overlays/*/config.yaml",
			"template_source_repos":  "https://github.com/myorg/other-service",
			"template_source_paths":  "deploy",
			"dest_server":            "https://kubernetes.default.svc",
			"dest_namespace":         "svc",
		}
	}
	evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{{
		ScopeID: "repo-gitops",
		Payload: map[string]any{
			"artifact_type": "argocd",
			"relative_path": "applicationsets/svc.yaml",
			"parsed_file_data": map[string]any{
				"argocd_applicationsets": []any{appSet("svc-one"), appSet("svc-two")},
			},
		},
	}}, appSetConfigRepoCatalog)

	template := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource)
	if len(template) != 1 {
		t.Fatalf("template-source evidence = %d, want 1 (seen-keyed): %#v", len(template), template)
	}
	if got := template[0].Details["argocd_applicationset_name"]; got != "svc-one" {
		t.Fatalf("argocd_applicationset_name = %#v, want svc-one (first wins, never restamped)", got)
	}
	if platform := evidenceOfKind(evidence, EvidenceKindArgoCDDestinationPlatform); len(platform) != 1 {
		t.Fatalf("platform evidence = %d, want 1: %#v", len(platform), platform)
	}
	for _, f := range evidence {
		if f.SourceRepoID != "" && f.SourceRepoID == f.TargetRepoID {
			t.Fatalf("self-loop evidence %s %s -> %s", f.EvidenceKind, f.SourceRepoID, f.TargetRepoID)
		}
	}
	if want := (ApplicationSetTemplateSourceStats{ControlConfig: 1}); stats.ApplicationSetTemplateSource != want {
		t.Fatalf("stats = %+v, want %+v", stats.ApplicationSetTemplateSource, want)
	}
}

// TestApplicationSetControlConfigStructuredPathMatchesYAMLPath runs the
// control-config shape through the parsed_file_data path and expects the same
// facts.
func TestApplicationSetControlConfigStructuredPathMatchesYAMLPath(t *testing.T) {
	t.Parallel()
	evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{
		appSetStructuredEnvelope("gitops-repo", "other-service", "https://kubernetes.default.svc"),
	}, appSetConfigRepoCatalog)

	wantControlConfigFacts(t, evidence, stats, 1, ApplicationSetTemplateSourceStats{ControlConfig: 1})

	// The structured path also stamps the first-party ref details that the
	// YAML path does not carry.
	fact := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource)[0]
	for key, want := range map[string]any{
		"first_party_ref_kind":       "argocd_applicationset_template_source",
		"first_party_ref_path":       "deploy",
		"argocd_applicationset_name": "svc",
	} {
		if got := fact.Details[key]; got != want {
			t.Fatalf("structured Details[%q] = %#v, want %#v", key, got, want)
		}
	}
}

// appSetIdentityConfig is a per-environment config.yaml in the repository the
// ApplicationSet generator reads. Its git.repoURL names no catalog repository,
// so the only template source that can resolve to a catalog repository is the
// bare service identity under identityKey.
func appSetIdentityConfig(identityKey, identityValue string) facts.Envelope {
	return facts.Envelope{
		ScopeID: "repo-app",
		Payload: map[string]any{
			"artifact_type": "yaml",
			"relative_path": "argocd/svc/overlays/prod/config.yaml",
			"content": `helm:
  repoURL: registry.example.invalid
  chart: charts/svc
git:
  repoURL: https://example.invalid/unrelated
` + identityKey + `: ` + identityValue + `
`,
		},
	}
}

// TestApplicationSetIdentitySelfReferenceEmitsTemplateSource pins the fuzziest
// way to reach the self-reference branch: a bare identity value in the config
// file (here releaseName) that matches the config repository's own alias. The
// fact must carry the bare name in deploy_repo_url and the usual 0.95.
func TestApplicationSetIdentitySelfReferenceEmitsTemplateSource(t *testing.T) {
	t.Parallel()
	evidence := discoverEvidence(t, []facts.Envelope{
		appSetConfigRepoSet("app-repo", appSetLiteralDestination),
		appSetIdentityConfig("releaseName", "app-repo"),
	}, appSetConfigRepoCatalog)

	templateSource := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource)
	if len(templateSource) != 1 {
		t.Fatalf("template-source evidence = %d, want 1: %#v", len(templateSource), templateSource)
	}
	fact := templateSource[0]
	if fact.RelationshipType != RelDeploysFrom || fact.SourceRepoID != "repo-gitops" || fact.TargetRepoID != "repo-app" {
		t.Fatalf("fact = %s %s -> %s, want DEPLOYS_FROM repo-gitops -> repo-app", fact.RelationshipType, fact.SourceRepoID, fact.TargetRepoID)
	}
	if got := fact.Details["deploy_repo_url"]; got != "app-repo" {
		t.Fatalf("deploy_repo_url = %#v, want the bare identity name app-repo", got)
	}
	if fact.Confidence != 0.95 {
		t.Fatalf("confidence = %v, want 0.95", fact.Confidence)
	}
	if got := fact.Details["self_reference"]; got != true {
		t.Fatalf("self_reference = %#v, want true", got)
	}
	if deploy := evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource); len(deploy) != 0 {
		t.Fatalf("deploy-source evidence = %#v, want none (it would be a self-loop)", deploy)
	}
}

// TestApplicationSetBroadIdentityDoesNotEmitTemplateSource pins the guard on
// the same path: a broad bare identity (isBroadArgoServiceIdentity) must not
// become a deployment edge, even when the alias it would match exists.
func TestApplicationSetBroadIdentityDoesNotEmitTemplateSource(t *testing.T) {
	t.Parallel()
	// One catalog repository per broad value, so each row reaches the guard in
	// argocdServiceIdentityValues and fails if that guard is removed: "api" and
	// "app" are in the broad list, "web" is rejected only by the length rule.
	catalog := append([]CatalogEntry{
		{RepoID: "repo-api", Aliases: []string{"api"}},
		{RepoID: "repo-short-app", Aliases: []string{"app"}},
		{RepoID: "repo-web", Aliases: []string{"web"}},
	}, appSetConfigRepoCatalog...)
	for _, tc := range []struct{ key, value string }{
		{"name", "api"},
		{"app", "app"},
		{"service", "web"},
	} {
		evidence := discoverEvidence(t, []facts.Envelope{
			appSetConfigRepoSet("app-repo", appSetLiteralDestination),
			appSetIdentityConfig(tc.key, tc.value),
		}, catalog)
		for _, kind := range []EvidenceKind{
			EvidenceKindArgoCDApplicationSetTemplateSource,
			EvidenceKindArgoCDApplicationSetDeploySource,
		} {
			if got := evidenceOfKind(evidence, kind); len(got) != 0 {
				t.Fatalf("%s: %s = %#v, want none for a broad identity", tc.key+"="+tc.value, kind, got)
			}
		}
	}
}

// appSetRelation names how the repository an ApplicationSet template deploys
// (D) relates to the repository its generator reads config from (G) and the
// repository that holds the ApplicationSet (the control repository, C).
type appSetRelation struct {
	name string
	// generatorAlias and configScope say where the generator reads config.
	generatorAlias string
	configScope    string
	// deployedAlias is the template source the config names.
	deployedAlias string
	// deployedRepoID is the catalog repository the template source resolves
	// to, or "" when it must not yield a deployment fact (it is the control
	// repository).
	deployedRepoID string
}

var appSetRelations = []appSetRelation{
	{name: "D==G", generatorAlias: "app-repo", configScope: "repo-app", deployedAlias: "app-repo", deployedRepoID: "repo-app"},
	{name: "D!=G", generatorAlias: "central-config", configScope: "repo-central", deployedAlias: "other-service", deployedRepoID: "repo-other"},
	{name: "D==C", generatorAlias: "central-config", configScope: "repo-central", deployedAlias: "gitops-repo", deployedRepoID: ""},
	{name: "G==C", generatorAlias: "gitops-repo", configScope: "repo-gitops", deployedAlias: "other-service", deployedRepoID: "repo-other"},
}

// appSetInvariantEnvelopes builds the YAML or the structured form of one
// relation and destination.
func appSetInvariantEnvelopes(relation appSetRelation, structured, literal bool) []facts.Envelope {
	destination, server := appSetTemplatedDestination, "{{ .server }}"
	if literal {
		destination, server = appSetLiteralDestination, "https://kubernetes.default.svc"
	}
	if structured {
		return []facts.Envelope{appSetStructuredEnvelope(relation.generatorAlias, relation.deployedAlias, server)}
	}
	return []facts.Envelope{
		appSetConfigRepoSet(relation.generatorAlias, destination),
		appSetConfigRepoConfig(relation.configScope, "prod", relation.deployedAlias),
	}
}

// TestApplicationSetRelationInvariants runs every relation of the deployed
// repository to the generator and control repositories, with a literal and a
// templated destination, through the YAML and the structured path. It pins two
// invariants: no fact runs from a repository to itself, and every template
// source that resolves to a catalog repository other than the control
// repository yields at least one DEPLOYS_FROM fact involving it, so a future
// silent skip fails here.
func TestApplicationSetRelationInvariants(t *testing.T) {
	t.Parallel()

	for _, relation := range appSetRelations {
		for _, structured := range []bool{false, true} {
			for _, literal := range []bool{true, false} {
				name := relation.name + "/yaml"
				if structured {
					name = relation.name + "/structured"
				}
				if literal {
					name += "/literal"
				} else {
					name += "/templated"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					evidence := discoverEvidence(t, appSetInvariantEnvelopes(relation, structured, literal), appSetConfigRepoCatalog)

					for _, fact := range evidence {
						if fact.SourceRepoID != "" && fact.SourceRepoID == fact.TargetRepoID {
							t.Fatalf("self-loop %s %s -> %s", fact.EvidenceKind, fact.SourceRepoID, fact.TargetRepoID)
						}
					}

					involving := 0
					for _, fact := range evidence {
						if fact.RelationshipType == RelDeploysFrom && relation.deployedRepoID != "" &&
							(fact.SourceRepoID == relation.deployedRepoID || fact.TargetRepoID == relation.deployedRepoID) {
							involving++
						}
					}
					if relation.deployedRepoID == "" {
						for _, kind := range []EvidenceKind{
							EvidenceKindArgoCDApplicationSetDeploySource,
							EvidenceKindArgoCDApplicationSetTemplateSource,
						} {
							if got := evidenceOfKind(evidence, kind); len(got) != 0 {
								t.Fatalf("control repo as template source produced %s: %#v", kind, got)
							}
						}
					} else if involving == 0 {
						t.Fatalf("template source %s resolves to %s but no DEPLOYS_FROM fact involves it: %#v",
							relation.deployedAlias, relation.deployedRepoID, evidence)
					}

					wantPlatform := 0
					if literal && relation.deployedRepoID != "" {
						wantPlatform = 1
					}
					if got := len(evidenceOfKind(evidence, EvidenceKindArgoCDDestinationPlatform)); got != wantPlatform {
						t.Fatalf("platform facts = %d, want %d", got, wantPlatform)
					}
				})
			}
		}
	}
}

// appSetStructuredEnvelope builds the parsed_file_data form of an
// ApplicationSet in repo-gitops. destServer is the literal or templated
// destination server ("" for none).
func appSetStructuredEnvelope(generatorRepo, templateRepo, destServer string) facts.Envelope {
	return facts.Envelope{
		ScopeID: "repo-gitops",
		Payload: map[string]any{
			"artifact_type": "argocd",
			"relative_path": "applicationsets/svc.yaml",
			"parsed_file_data": map[string]any{
				"argocd_applicationsets": []any{
					map[string]any{
						"name":                   "svc",
						"generator_source_repos": "https://github.com/myorg/" + generatorRepo,
						"generator_source_paths": "argocd/svc/overlays/*/config.yaml",
						"template_source_repos":  "https://github.com/myorg/" + templateRepo,
						"template_source_paths":  "deploy",
						"dest_server":            destServer,
						"dest_namespace":         "svc",
					},
				},
			},
		},
	}
}

// TestApplicationSetTemplateSourceStatsCountsEachOutcome pins the exact tally
// for each outcome, for the YAML and the structured path.
func TestApplicationSetTemplateSourceStatsCountsEachOutcome(t *testing.T) {
	t.Parallel()

	const literal = "https://kubernetes.default.svc"
	const templated = "{{ .server }}"
	cases := []struct {
		name      string
		envelopes []facts.Envelope
		want      ApplicationSetTemplateSourceStats
	}{
		{
			name: "yaml deploy source",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("central-config", appSetLiteralDestination),
				appSetConfigRepoConfig("repo-central", "prod", "other-service"),
			},
			want: ApplicationSetTemplateSourceStats{DeploySource: 1},
		},
		{
			name: "yaml deploy source templated destination",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("central-config", appSetTemplatedDestination),
				appSetConfigRepoConfig("repo-central", "prod", "other-service"),
			},
			want: ApplicationSetTemplateSourceStats{DeploySource: 1, SkippedTemplatedDestination: 1},
		},
		{
			name: "yaml self reference",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("app-repo", appSetLiteralDestination),
				appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
			},
			want: ApplicationSetTemplateSourceStats{SelfReference: 1},
		},
		{
			name: "yaml self reference many overlays tallies once",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("app-repo", appSetTemplatedDestination),
				appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
				appSetConfigRepoConfig("repo-app", "staging", "app-repo"),
			},
			want: ApplicationSetTemplateSourceStats{SelfReference: 1, SkippedTemplatedDestination: 1},
		},
		{
			name: "yaml control repo as template source",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("central-config", appSetLiteralDestination),
				appSetConfigRepoConfig("repo-central", "prod", "gitops-repo"),
				appSetConfigRepoConfig("repo-central", "staging", "gitops-repo"),
			},
			want: ApplicationSetTemplateSourceStats{SkippedControlRepo: 1},
		},
		{
			name: "yaml control config",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("gitops-repo", appSetLiteralDestination),
				appSetConfigRepoConfig("repo-gitops", "prod", "other-service"),
			},
			want: ApplicationSetTemplateSourceStats{ControlConfig: 1},
		},
		{
			name: "yaml control config templated destination",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("gitops-repo", appSetTemplatedDestination),
				appSetConfigRepoConfig("repo-gitops", "prod", "other-service"),
			},
			want: ApplicationSetTemplateSourceStats{ControlConfig: 1, SkippedTemplatedDestination: 1},
		},
		{
			name: "yaml control config many overlays tallies once",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("gitops-repo", appSetLiteralDestination),
				appSetConfigRepoConfig("repo-gitops", "prod", "other-service"),
				appSetConfigRepoConfig("repo-gitops", "staging", "other-service"),
			},
			want: ApplicationSetTemplateSourceStats{ControlConfig: 1},
		},
		{
			name: "yaml config only repo counts nothing",
			envelopes: []facts.Envelope{
				appSetConfigRepoSet("central-config", appSetLiteralDestination),
				appSetConfigRepoConfig("repo-central", "prod", "unindexed-repo"),
			},
			want: ApplicationSetTemplateSourceStats{},
		},
		{
			name:      "structured deploy source",
			envelopes: []facts.Envelope{appSetStructuredEnvelope("central-config", "other-service", literal)},
			want:      ApplicationSetTemplateSourceStats{DeploySource: 1},
		},
		{
			name:      "structured deploy source templated destination",
			envelopes: []facts.Envelope{appSetStructuredEnvelope("central-config", "other-service", templated)},
			want:      ApplicationSetTemplateSourceStats{DeploySource: 1, SkippedTemplatedDestination: 1},
		},
		{
			name:      "structured self reference",
			envelopes: []facts.Envelope{appSetStructuredEnvelope("app-repo", "app-repo", literal)},
			want:      ApplicationSetTemplateSourceStats{SelfReference: 1},
		},
		{
			name:      "structured self reference templated destination",
			envelopes: []facts.Envelope{appSetStructuredEnvelope("app-repo", "app-repo", templated)},
			want:      ApplicationSetTemplateSourceStats{SelfReference: 1, SkippedTemplatedDestination: 1},
		},
		{
			name:      "structured control repo as template source",
			envelopes: []facts.Envelope{appSetStructuredEnvelope("central-config", "gitops-repo", literal)},
			want:      ApplicationSetTemplateSourceStats{SkippedControlRepo: 1},
		},
		{
			name:      "structured control config",
			envelopes: []facts.Envelope{appSetStructuredEnvelope("gitops-repo", "other-service", literal)},
			want:      ApplicationSetTemplateSourceStats{ControlConfig: 1},
		},
		{
			name:      "structured control config templated destination",
			envelopes: []facts.Envelope{appSetStructuredEnvelope("gitops-repo", "other-service", templated)},
			want:      ApplicationSetTemplateSourceStats{ControlConfig: 1, SkippedTemplatedDestination: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, stats := discoverEvidenceWithStats(t, tc.envelopes, appSetConfigRepoCatalog)
			if stats.ApplicationSetTemplateSource != tc.want {
				t.Fatalf("stats = %+v, want %+v", stats.ApplicationSetTemplateSource, tc.want)
			}
		})
	}
}

// TestApplicationSetTemplateSourceStatsMatchEmittedFacts guards the per-fact
// contract: the two emit outcomes equal the number of facts of their kind.
func TestApplicationSetTemplateSourceStatsMatchEmittedFacts(t *testing.T) {
	t.Parallel()
	evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{
		appSetConfigRepoSet("app-repo", appSetLiteralDestination),
		appSetConfigRepoConfig("repo-app", "prod", "app-repo"),
		appSetConfigRepoConfig("repo-app", "staging", "app-repo"),
	}, appSetConfigRepoCatalog)

	if got, want := stats.ApplicationSetTemplateSource.SelfReference,
		len(evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetTemplateSource)); got != want {
		t.Fatalf("self_reference = %d, facts = %d", got, want)
	}
	if got, want := stats.ApplicationSetTemplateSource.DeploySource,
		len(evidenceOfKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource)); got != want {
		t.Fatalf("deploy_source = %d, facts = %d", got, want)
	}
}
