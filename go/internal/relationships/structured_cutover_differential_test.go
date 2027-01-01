// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestStructuredAnsibleCoversEveryRawValue proves that structured
// parsed_file_data Ansible buckets cover every relationship value produced by
// a raw YAML Ansible walker across playbooks, role tasks/meta dependencies,
// playbook imports, vars/inventory explicit git role refs, and vault safety.
func TestStructuredAnsibleCoversEveryRawValue(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-shared-roles", Aliases: []string{"ansible-shared-roles"}},
		{RepoID: "repo-java-role", Aliases: []string{"shared-java-role"}},
		{RepoID: "repo-tomcat-role", Aliases: []string{"shared-tomcat-role"}},
		{RepoID: "repo-billing", Aliases: []string{"billing-service"}},
	}

	cases := []struct {
		name           string
		filePath       string
		rawContent     string
		parsedFileData map[string]any
		wantTargets    []string
	}{
		{
			name:     "playbook roles, import_playbook, and task include/import_role",
			filePath: "playbooks/site.yml",
			rawContent: `- hosts: all
  roles:
    - role: payments-service
      src: git+https://github.com/myorg/payments-service.git
    - ansible-shared-roles
  tasks:
    - name: Include java role
      ansible.builtin.include_role:
        name: shared-java-role
    - name: Import tomcat role
      import_role:
        name: shared-tomcat-role
- import_playbook: billing-service.yml
`,
			parsedFileData: map[string]any{
				"ansible_role_references": []any{
					map[string]any{
						"reference_key": "roles",
						"role_name":     "payments-service",
						"source_ref":    "git+https://github.com/myorg/payments-service.git",
					},
					map[string]any{
						"reference_key": "roles",
						"role_name":     "ansible-shared-roles",
						"source_ref":    "ansible-shared-roles",
					},
					map[string]any{
						"reference_key": "ansible.builtin.include_role",
						"role_name":     "shared-java-role",
						"source_ref":    "shared-java-role",
					},
					map[string]any{
						"reference_key": "import_role",
						"role_name":     "shared-tomcat-role",
						"source_ref":    "shared-tomcat-role",
					},
					map[string]any{
						"reference_key": "import_playbook",
						"source_ref":    "billing-service.yml",
					},
				},
			},
			wantTargets: []string{
				"ANSIBLE_ROLE_REFERENCE->repo-billing",
				"ANSIBLE_ROLE_REFERENCE->repo-java-role",
				"ANSIBLE_ROLE_REFERENCE->repo-payments",
				"ANSIBLE_ROLE_REFERENCE->repo-shared-roles",
				"ANSIBLE_ROLE_REFERENCE->repo-tomcat-role",
			},
		},
		{
			name:     "role meta dependencies",
			filePath: "roles/app/meta/main.yml",
			rawContent: `dependencies:
  - role: shared-tomcat-role
    src: git+https://github.com/myorg/shared-tomcat-role.git
`,
			parsedFileData: map[string]any{
				"ansible_metadata": map[string]any{
					"dependencies": []any{
						map[string]any{
							"role": "shared-tomcat-role",
							"src":  "git+https://github.com/myorg/shared-tomcat-role.git",
						},
					},
				},
			},
			wantTargets: []string{
				"ANSIBLE_ROLE_REFERENCE->repo-tomcat-role",
			},
		},
		{
			name:     "vars and inventory ignore import_playbook and non-git roles",
			filePath: "group_vars/all.yml",
			rawContent: `import_playbook: billing-service.yml
ansible_roles:
  - payments-service
  - git+https://github.com/myorg/ansible-shared-roles.git
`,
			parsedFileData: map[string]any{
				"ansible_playbook_imports": []any{"billing-service.yml"},
				"ansible_roles": []any{
					"payments-service",
					"git+https://github.com/myorg/ansible-shared-roles.git",
				},
			},
			wantTargets: []string{
				"ANSIBLE_ROLE_REFERENCE->repo-shared-roles",
			},
		},
		{
			name:       "vault payload emits zero evidence",
			filePath:   "group_vars/prod.yml",
			rawContent: "$ANSIBLE_VAULT;1.1;AES256\n3132333435363738\n",
			parsedFileData: map[string]any{
				"ansible_vault": true,
				"ansible_roles": []any{"git+https://github.com/myorg/payments-service.git"},
			},
			wantTargets: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rawMatcher := newCatalogMatcher(catalog)
			rawEvidence := discoverAnsibleEvidence(
				"repo-ops", tc.filePath, tc.rawContent, rawMatcher, make(map[evidenceKey]struct{}),
			)
			structuredMatcher := newCatalogMatcher(catalog)
			structuredEvidence := discoverStructuredAnsibleEvidence(
				"repo-ops", tc.filePath, tc.rawContent, tc.parsedFileData, structuredMatcher, make(map[evidenceKey]struct{}),
			)

			rawKeys := evidenceTargetKinds(rawEvidence)
			structuredKeys := evidenceTargetKinds(structuredEvidence)
			if len(rawKeys) != len(structuredKeys) {
				t.Fatalf("structured keys %v != raw keys %v", sortedMapKeys(structuredKeys), sortedMapKeys(rawKeys))
			}
			for key := range rawKeys {
				if _, ok := structuredKeys[key]; !ok {
					t.Errorf("structured Ansible missed raw value %q (structured=%v, raw=%v)",
						key, sortedMapKeys(structuredKeys), sortedMapKeys(rawKeys))
				}
			}
			if len(tc.wantTargets) == 0 {
				if len(structuredEvidence) != 0 {
					t.Fatalf("expected zero evidence, got %+v", structuredEvidence)
				}
				return
			}
			requirePairs(t, structuredEvidence, tc.wantTargets...)
		})
	}
}

// TestStructuredHelmCoversEveryRawValue matches
// TestStructuredKustomizeCoversEveryRawValue for Helm Chart.yaml:
//   - On dependency-only fixtures, discoverStructuredHelmEvidence covers every
//     raw value from discoverHelmEvidence.
//   - On real eshu-parser v0.4.0 output for chartFreeTextFixture (which emits
//     name/dependencies/dependency_repositories only, without home/sources)
//     paired with a sibling content fact, DiscoverEvidence preserves all four
//     targets (repo-billing, repo-inventory, repo-orders, repo-shipping) with
//     zero loss and zero duplicates.
//   - When helm_charts also carries structured home/sources attributes,
//     discoverStructuredHelmEvidence covers every raw value including home and
//     sources directly.
func TestStructuredHelmCoversEveryRawValue(t *testing.T) {
	t.Parallel()

	t.Run("dependencies only recorded fixture", func(t *testing.T) {
		t.Parallel()

		const source = `name: checkout-service
version: 1.2.3
appVersion: "2.0.0"
dependencies:
  - name: redis
    repository: https://charts.example.test/redis
`
		payload := parseFixtureForTest(t, "helm_chart", source)

		matcherFor := func() (*catalogMatcher, map[evidenceKey]struct{}) {
			return newCatalogMatcher([]CatalogEntry{
				{RepoID: "repo-redis-chart", Aliases: []string{"redis"}},
			}), make(map[evidenceKey]struct{})
		}

		structuredMatcher, structuredSeen := matcherFor()
		structured := discoverStructuredHelmEvidence(
			"repo-checkout", "Chart.yaml", "sha-helm-1", payload, nil, structuredMatcher, structuredSeen,
		)

		rawMatcher, rawSeen := matcherFor()
		raw := discoverHelmEvidence(
			"repo-checkout", "Chart.yaml", source, "sha-helm-1", rawMatcher, rawSeen,
		)

		rawKeys := evidenceTargetKinds(raw)
		structuredKeys := evidenceTargetKinds(structured)
		if len(rawKeys) == 0 {
			t.Fatal("raw Helm path produced no evidence; fixture does not match catalog")
		}
		for key := range rawKeys {
			if _, ok := structuredKeys[key]; !ok {
				t.Errorf("structured Helm missed raw value %q (structured=%v, raw=%v)",
					key, sortedMapKeys(structuredKeys), sortedMapKeys(rawKeys))
			}
		}
	})

	t.Run("v0.4.0 file plus sibling content preserves all four chartFreeTextFixture targets", func(t *testing.T) {
		t.Parallel()

		parsed := parseFixtureForTest(t, "Chart.yaml", chartFreeTextFixture)
		envelopes := []facts.Envelope{
			{
				FactKind: "file",
				ScopeID:  "repo-deploy",
				Payload: map[string]any{
					"artifact_type":    "helm",
					"relative_path":    "charts/app/Chart.yaml",
					"parsed_file_data": parsed,
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-deploy",
				Payload: map[string]any{
					"artifact_type": "helm",
					"relative_path": "charts/app/Chart.yaml",
					"content":       chartFreeTextFixture,
				},
			},
		}

		dual := DiscoverEvidence(envelopes, shortNamedCatalog())
		requireNoBogusShortRepoEvidence(t, dual)
		requirePairs(t, dual,
			"HELM_CHART_REFERENCE->repo-billing",
			"HELM_CHART_REFERENCE->repo-inventory",
			"HELM_CHART_REFERENCE->repo-orders",
			"HELM_CHART_REFERENCE->repo-shipping",
		)
		if deduped := DedupeEvidenceFacts(dual); len(deduped) != len(dual) {
			t.Fatalf("dual file+content Helm discovery emitted duplicates: len=%d deduped=%d (%+v)", len(dual), len(deduped), dual)
		}

		rawOnly := DiscoverEvidence([]facts.Envelope{envelopes[1]}, shortNamedCatalog())
		dualKeys := evidenceTargetKinds(dual)
		rawKeys := evidenceTargetKinds(rawOnly)
		if len(dualKeys) != len(rawKeys) {
			t.Fatalf("dual file+content keys %v != raw-only keys %v", sortedMapKeys(dualKeys), sortedMapKeys(rawKeys))
		}
		for key := range rawKeys {
			if _, ok := dualKeys[key]; !ok {
				t.Errorf("dual file+content missed raw key %q (dual=%v, raw=%v)",
					key, sortedMapKeys(dualKeys), sortedMapKeys(rawKeys))
			}
		}
	})

	t.Run("structured home and sources attributes cover every raw value", func(t *testing.T) {
		t.Parallel()

		structuredPayload := map[string]any{
			"helm_charts": []any{
				map[string]any{
					"name":                    "checkout-service",
					"home":                    "https://github.com/acme/billing-service",
					"sources":                 []any{"https://github.com/acme/orders-service"},
					"dependencies":            "base,inventory-service",
					"dependency_repositories": "../inventory-service,https://github.com/acme/shipping-service",
				},
			},
		}

		structured := discoverStructuredHelmEvidence(
			"repo-deploy", "charts/app/Chart.yaml", "sha-helm-2",
			structuredPayload, nil, newCatalogMatcher(shortNamedCatalog()), make(map[evidenceKey]struct{}),
		)
		raw := discoverHelmEvidence(
			"repo-deploy", "charts/app/Chart.yaml", chartFreeTextFixture, "sha-helm-2",
			newCatalogMatcher(shortNamedCatalog()), make(map[evidenceKey]struct{}),
		)

		rawKeys := evidenceTargetKinds(raw)
		structuredKeys := evidenceTargetKinds(structured)
		for key := range rawKeys {
			if _, ok := structuredKeys[key]; !ok {
				t.Errorf("structured Helm with home/sources missed raw value %q (structured=%v, raw=%v)",
					key, sortedMapKeys(structuredKeys), sortedMapKeys(rawKeys))
			}
		}
	})
}

// TestStructuredArgoCDCoversEveryRawValue matches
// TestStructuredKustomizeCoversEveryRawValue for Argo CD Application and
// ApplicationSet manifests: every repository and destination platform extracted
// by discoverArgoCDEvidence on the recorded parser fixtures is covered by
// discoverStructuredArgoCDEvidence.
func TestStructuredArgoCDCoversEveryRawValue(t *testing.T) {
	t.Parallel()

	const appSource = `apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: checkout
  namespace: argocd
spec:
  project: default
  source:
    repoURL: https://github.com/example/checkout-deploy
    path: overlays/prod
    targetRevision: main
  destination:
    server: https://kubernetes.default.svc
    namespace: checkout
`
	const appSetSource = `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: checkout-envs
  namespace: argocd
spec:
  generators:
  - git:
      repoURL: https://github.com/example/checkout-config
      directories:
      - path: envs/*
  template:
    spec:
      project: default
      source:
        repoURL: https://github.com/example/checkout-deploy
        path: overlays/prod
      destination:
        server: https://kubernetes.default.svc
        namespace: checkout
`
	appPayload := parseFixtureForTest(t, "argocd_application", appSource)
	appSetPayload := parseFixtureForTest(t, "argocd_applicationset", appSetSource)

	catalog := []CatalogEntry{
		{RepoID: "repo-checkout-deploy", Aliases: []string{"checkout-deploy"}},
		{RepoID: "repo-checkout-config", Aliases: []string{"checkout-config"}},
	}

	t.Run("application", func(t *testing.T) {
		t.Parallel()

		raw := discoverArgoCDEvidence(
			"repo-appdef", "application.yaml", appSource,
			newCatalogMatcher(catalog), make(map[evidenceKey]struct{}), nil, &DiscoveryStats{},
		)
		structured := discoverStructuredArgoCDEvidence(
			"repo-appdef", "application.yaml", appPayload, nil,
			newCatalogMatcher(catalog), make(map[evidenceKey]struct{}), &DiscoveryStats{},
		)
		rawKeys := evidenceTargetKinds(raw)
		structuredKeys := evidenceTargetKinds(structured)
		if len(rawKeys) == 0 {
			t.Fatal("raw Argo CD Application path produced no evidence")
		}
		for key := range rawKeys {
			if _, ok := structuredKeys[key]; !ok {
				t.Errorf("structured Argo CD Application missed raw value %q (structured=%v, raw=%v)",
					key, sortedMapKeys(structuredKeys), sortedMapKeys(rawKeys))
			}
		}
	})

	t.Run("applicationset", func(t *testing.T) {
		t.Parallel()

		// Use a git files generator path so raw and structured both emit discovery + deploy_source.
		const fileGenSource = `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: checkout-envs
spec:
  generators:
    - git:
        repoURL: https://github.com/example/checkout-config
        files:
          - path: envs/*/config.yaml
  template:
    spec:
      source:
        repoURL: https://github.com/example/checkout-deploy
        path: overlays/prod
      destination:
        server: https://kubernetes.default.svc
        namespace: checkout
`
		raw := discoverArgoCDEvidence(
			"repo-appdef", "applicationset.yaml", fileGenSource,
			newCatalogMatcher(catalog), make(map[evidenceKey]struct{}), nil, &DiscoveryStats{},
		)
		structured := discoverStructuredArgoCDEvidence(
			"repo-appdef", "applicationset.yaml", appSetPayload, nil,
			newCatalogMatcher(catalog), make(map[evidenceKey]struct{}), &DiscoveryStats{},
		)
		rawKeys := evidenceTargetKinds(raw)
		structuredKeys := evidenceTargetKinds(structured)
		if len(rawKeys) == 0 {
			t.Fatal("raw Argo CD ApplicationSet path produced no evidence")
		}
		for key := range rawKeys {
			if _, ok := structuredKeys[key]; !ok {
				t.Errorf("structured Argo CD ApplicationSet missed raw value %q (structured=%v, raw=%v)",
					key, sortedMapKeys(structuredKeys), sortedMapKeys(rawKeys))
			}
		}
	})
}

// TestContentFactSkipsRawFallbackWhenStructuredFilePresent proves that when a
// file fact carries structured parsed_file_data for Helm, Kustomize, or Argo CD,
// a sibling content fact for the same (repo, relative_path) does NOT dispatch
// into raw YAML fallback branches. Each subtest places a decoy repository
// reference only in the sibling content fact; if the raw YAML branch ran on
// the content fact, the decoy target would leak into the discovered evidence.
func TestContentFactSkipsRawFallbackWhenStructuredFilePresent(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-decoy", Aliases: []string{"decoy-raw-only"}},
	}

	t.Run("helm chart v0.4.0 suppresses raw dependencies while preserving home and sources", func(t *testing.T) {
		t.Parallel()

		extCatalog := append(append([]CatalogEntry(nil), catalog...),
			CatalogEntry{RepoID: "repo-billing", Aliases: []string{"billing-service"}},
			CatalogEntry{RepoID: "repo-orders", Aliases: []string{"orders-service"}},
		)
		envelopes := []facts.Envelope{
			{
				FactKind: "file",
				ScopeID:  "repo-deploy",
				Payload: map[string]any{
					"artifact_type": "helm",
					"relative_path": "charts/app/Chart.yaml",
					"parsed_file_data": map[string]any{
						"helm_charts": []any{
							map[string]any{
								"name":                    "app",
								"dependencies":            "payments-service",
								"dependency_repositories": "https://charts.example.test/payments-service",
							},
						},
					},
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-deploy",
				Payload: map[string]any{
					"artifact_type": "helm",
					"relative_path": "charts/app/Chart.yaml",
					"content": `name: app
home: https://github.com/acme/billing-service
sources:
  - https://github.com/acme/orders-service
dependencies:
  - name: decoy-raw-only
    repository: https://charts.example.test/decoy-raw-only
`,
				},
			},
		}

		evidence := DiscoverEvidence(envelopes, extCatalog)
		requirePairs(t, evidence,
			"HELM_CHART_REFERENCE->repo-billing",
			"HELM_CHART_REFERENCE->repo-orders",
			"HELM_CHART_REFERENCE->repo-payments",
		)
	})

	t.Run("helm chart with structured home and sources skips raw fallback completely", func(t *testing.T) {
		t.Parallel()

		envelopes := []facts.Envelope{
			{
				FactKind: "file",
				ScopeID:  "repo-deploy",
				Payload: map[string]any{
					"artifact_type": "helm",
					"relative_path": "charts/app/Chart.yaml",
					"parsed_file_data": map[string]any{
						"helm_charts": []any{
							map[string]any{
								"name":                    "app",
								"home":                    "",
								"sources":                 []any{},
								"dependencies":            "payments-service",
								"dependency_repositories": "https://charts.example.test/payments-service",
							},
						},
					},
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-deploy",
				Payload: map[string]any{
					"artifact_type": "helm",
					"relative_path": "charts/app/Chart.yaml",
					"content": `name: app
home: https://github.com/acme/decoy-raw-only
sources:
  - https://github.com/acme/decoy-raw-only
dependencies:
  - name: decoy-raw-only
    repository: https://charts.example.test/decoy-raw-only
`,
				},
			},
		}

		evidence := DiscoverEvidence(envelopes, catalog)
		requirePairs(t, evidence, "HELM_CHART_REFERENCE->repo-payments")
	})

	t.Run("ansible structured buckets suppress raw fallback", func(t *testing.T) {
		t.Parallel()

		envelopes := []facts.Envelope{
			{
				FactKind: "file",
				ScopeID:  "repo-ops",
				Payload: map[string]any{
					"artifact_type": "ansible_playbook",
					"relative_path": "playbooks/site.yml",
					"parsed_file_data": map[string]any{
						"ansible_role_references": []any{
							map[string]any{
								"reference_key": "roles",
								"role_name":     "payments-service",
								"source_ref":    "git+https://github.com/acme/payments-service.git",
							},
						},
					},
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-ops",
				Payload: map[string]any{
					"artifact_type": "ansible_playbook",
					"relative_path": "playbooks/site.yml",
					"content": `- hosts: all
  roles:
    - role: decoy-raw-only
      src: git+https://github.com/acme/decoy-raw-only.git
`,
				},
			},
		}

		evidence := DiscoverEvidence(envelopes, catalog)
		requirePairs(t, evidence, "ANSIBLE_ROLE_REFERENCE->repo-payments")
	})

	t.Run("ansible v0.4.0 file fact without role buckets retains raw fallback", func(t *testing.T) {
		t.Parallel()

		envelopes := []facts.Envelope{
			{
				FactKind: "file",
				ScopeID:  "repo-ops",
				Payload: map[string]any{
					"artifact_type": "ansible_playbook",
					"relative_path": "playbooks/site.yml",
					"parsed_file_data": map[string]any{
						"variables":            []any{map[string]any{"name": "hosts", "value": "all"}},
						"iac_runtime_evidence": map[string]any{"State": "parsed_empty"},
					},
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-ops",
				Payload: map[string]any{
					"artifact_type": "ansible_playbook",
					"relative_path": "playbooks/site.yml",
					"content": `- hosts: all
  roles:
    - role: payments-service
      src: git+https://github.com/acme/payments-service.git
`,
				},
			},
		}

		evidence := DiscoverEvidence(envelopes, catalog)
		requirePairs(t, evidence, "ANSIBLE_ROLE_REFERENCE->repo-payments")
	})

	t.Run("kustomize overlay", func(t *testing.T) {
		t.Parallel()

		envelopes := []facts.Envelope{
			{
				FactKind: "file",
				ScopeID:  "repo-deploy",
				Payload: map[string]any{
					"relative_path": "overlays/prod/kustomization.yaml",
					"parsed_file_data": map[string]any{
						"kustomize_overlays": []any{
							map[string]any{
								"name":          "kustomization",
								"resource_refs": []any{"github.com/acme/payments-service//k8s"},
							},
						},
					},
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-deploy",
				Payload: map[string]any{
					"relative_path": "overlays/prod/kustomization.yaml",
					"content":       "resources:\n  - github.com/acme/decoy-raw-only//k8s\n",
				},
			},
		}

		evidence := DiscoverEvidence(envelopes, catalog)
		requirePairs(t, evidence, "KUSTOMIZE_RESOURCE_REFERENCE->repo-payments")
	})

	t.Run("argocd application", func(t *testing.T) {
		t.Parallel()

		envelopes := []facts.Envelope{
			{
				FactKind: "file",
				ScopeID:  "repo-gitops",
				Payload: map[string]any{
					"artifact_type": "argocd",
					"relative_path": "apps/payments.yaml",
					"parsed_file_data": map[string]any{
						"argocd_applications": []any{
							map[string]any{
								"name":        "payments",
								"source_repo": "https://github.com/acme/payments-service.git",
							},
						},
					},
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-gitops",
				Payload: map[string]any{
					"artifact_type": "argocd",
					"relative_path": "apps/payments.yaml",
					"content":       "kind: Application\nspec:\n  source:\n    repoURL: https://github.com/acme/decoy-raw-only.git\n",
				},
			},
		}

		evidence := DiscoverEvidence(envelopes, catalog)
		requirePairs(t, evidence, "ARGOCD_APPLICATION_SOURCE->repo-payments")
	})

	t.Run("argocd templated applicationset retains content template evaluation", func(t *testing.T) {
		t.Parallel()

		envelopes := []facts.Envelope{
			{
				FactKind: "file",
				ScopeID:  "repo-gitops",
				Payload: map[string]any{
					"artifact_type": "argocd",
					"relative_path": "appset.yaml",
					"parsed_file_data": map[string]any{
						"argocd_applicationsets": []any{
							map[string]any{
								"name":                   "templated",
								"generator_source_repos": "https://github.com/acme/gitops-config.git",
								"generator_source_paths": "apps/*/config.yaml",
								"template_source_repos":  "",
							},
						},
					},
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-gitops",
				Payload: map[string]any{
					"artifact_type": "argocd",
					"relative_path": "appset.yaml",
					"content":       "kind: ApplicationSet\nspec:\n  generators:\n    - git:\n        repoURL: https://github.com/acme/gitops-config.git\n        files:\n          - path: apps/*/config.yaml\n  template:\n    spec:\n      source:\n        repoURL: '{{ .repo }}'\n",
				},
			},
			{
				FactKind: "content",
				ScopeID:  "repo-config",
				Payload: map[string]any{
					"relative_path": "apps/payments/config.yaml",
					"content":       "repo: https://github.com/acme/payments-service.git\n",
				},
			},
		}

		extCatalog := append(catalog, CatalogEntry{RepoID: "repo-config", Aliases: []string{"gitops-config"}})
		evidence := DiscoverEvidence(envelopes, extCatalog)
		if !hasDeploySourceEdge(evidence, "repo-payments") {
			t.Fatalf("templated ApplicationSet lost dynamic deploy-source edge: %+v", evidence)
		}
	})
}

// TestDiscoverStructuredCloudFormationTemplateURLEvidence proves structured
// cloudformation_resources TemplateURL references emit CLOUDFORMATION_TEMPLATE_URL
// DEPLOYS_FROM evidence while skipping false-evaluated conditions and
// unevaluated intrinsic maps.
func TestDiscoverStructuredCloudFormationTemplateURLEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-platform-stack",
			Payload: map[string]any{
				"relative_path": "stacks/root.yaml",
				"commit_sha":    "cfn-sha-1",
				"parsed_file_data": map[string]any{
					"cloudformation_resources": []any{
						map[string]any{
							"name":          "NetworkStack",
							"resource_type": "AWS::CloudFormation::Stack",
							"template_url":  "https://s3.amazonaws.com/acme-templates/network-infra/vpc.yaml",
						},
						map[string]any{
							"name":          "ServerlessApp",
							"resource_type": "AWS::Serverless::Application",
							"template_url":  "https://github.com/acme/shared-lambda-templates/app.yaml",
						},
						map[string]any{
							"name":                "DisabledStack",
							"resource_type":       "AWS::CloudFormation::Stack",
							"template_url":        "https://s3.amazonaws.com/acme-templates/disabled-service/stack.yaml",
							"condition":           "IsProd",
							"condition_evaluated": true,
							"condition_value":     false,
						},
						map[string]any{
							"name":          "DynamicStack",
							"resource_type": "AWS::CloudFormation::Stack",
							"template_url":  "map[Fn::Sub:https://s3.amazonaws.com/${Bucket}/payments-service/stack.yaml]",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-network", Aliases: []string{"network-infra"}},
		{RepoID: "repo-lambda", Aliases: []string{"shared-lambda-templates"}},
		{RepoID: "repo-disabled", Aliases: []string{"disabled-service"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	requirePairs(t, evidence,
		"CLOUDFORMATION_TEMPLATE_URL->repo-lambda",
		"CLOUDFORMATION_TEMPLATE_URL->repo-network",
	)
	for _, ev := range evidence {
		if ev.RelationshipType != RelDeploysFrom {
			t.Errorf("RelationshipType = %q, want %q", ev.RelationshipType, RelDeploysFrom)
		}
		if got, _ := ev.Details["commit_sha"].(string); got != "cfn-sha-1" {
			t.Errorf("Details[commit_sha] = %q, want cfn-sha-1", got)
		}
		if got, _ := ev.Details["extractor"].(string); got != "cloudformation" {
			t.Errorf("Details[extractor] = %q, want cloudformation", got)
		}
	}
}

// TestDiscoverStructuredCloudFormationCrossStackImportEvidence proves
// cloudformation_cross_stack_imports resolve uniquely against
// cloudformation_cross_stack_exports across repositories, fail closed on
// ambiguous multi-exporter names, ignore unevaluated intrinsics, and never
// emit same-repository self-loops.
func TestDiscoverStructuredCloudFormationCrossStackImportEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-network",
			Payload: map[string]any{
				"relative_path": "vpc.yaml",
				"parsed_file_data": map[string]any{
					"cloudformation_cross_stack_exports": []any{
						map[string]any{"name": "prod-shared-vpc-id"},
						map[string]any{"name": "ambiguous-subnet-id"},
						map[string]any{"name": "map[Fn::Sub:${AWS::StackName}-RoleArn]"},
					},
				},
			},
		},
		{
			ScopeID: "repo-network-secondary",
			Payload: map[string]any{
				"relative_path": "vpc-alt.yaml",
				"parsed_file_data": map[string]any{
					"cloudformation_cross_stack_exports": []any{
						map[string]any{"name": "ambiguous-subnet-id"},
					},
				},
			},
		},
		{
			ScopeID: "repo-app",
			Payload: map[string]any{
				"relative_path": "app-stack.yaml",
				"commit_sha":    "app-sha-2",
				"parsed_file_data": map[string]any{
					"cloudformation_cross_stack_exports": []any{
						map[string]any{"name": "app-internal-topic"},
					},
					"cloudformation_cross_stack_imports": []any{
						map[string]any{"name": "prod-shared-vpc-id"},
						map[string]any{"name": "ambiguous-subnet-id"},
						map[string]any{"name": "app-internal-topic"},
						map[string]any{"name": "map[Fn::Sub:${AWS::StackName}-RoleArn]"},
						map[string]any{"name": "unexported-value"},
					},
				},
			},
		},
	}

	evidence := DiscoverEvidence(envelopes, nil)
	if len(evidence) != 1 {
		t.Fatalf("len(evidence) = %d, want 1: %+v", len(evidence), evidence)
	}
	got := evidence[0]
	if got.EvidenceKind != EvidenceKindCloudFormationCrossStackImport {
		t.Fatalf("EvidenceKind = %q, want %q", got.EvidenceKind, EvidenceKindCloudFormationCrossStackImport)
	}
	if got.RelationshipType != RelReadsConfigFrom {
		t.Fatalf("RelationshipType = %q, want %q", got.RelationshipType, RelReadsConfigFrom)
	}
	if got.SourceRepoID != "repo-app" || got.TargetRepoID != "repo-network" {
		t.Fatalf("edge = %s -> %s, want repo-app -> repo-network", got.SourceRepoID, got.TargetRepoID)
	}
	if got.Details["export_name"] != "prod-shared-vpc-id" {
		t.Fatalf("Details[export_name] = %#v, want prod-shared-vpc-id", got.Details["export_name"])
	}
	if got.Details["commit_sha"] != "app-sha-2" {
		t.Fatalf("Details[commit_sha] = %#v, want app-sha-2", got.Details["commit_sha"])
	}
}

func sortedMapKeys(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
