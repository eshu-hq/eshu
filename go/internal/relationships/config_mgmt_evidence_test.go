// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestDiscoverAnsibleRoleReferenceEvidence(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	cases := []struct {
		name      string
		envelopes []facts.Envelope
	}{
		{
			name: "raw content fallback",
			envelopes: []facts.Envelope{
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"artifact_type": "ansible_playbook",
						"relative_path": "playbooks/site.yml",
						"content": `- hosts: all
  roles:
    - role: payments-service
      src: git+https://github.com/myorg/payments-service.git
`,
					},
				},
			},
		},
		{
			name: "structured parsed_file_data",
			envelopes: []facts.Envelope{
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"artifact_type": "ansible_playbook",
						"relative_path": "playbooks/site.yml",
						"parsed_file_data": map[string]any{
							"ansible_role_references": []any{
								map[string]any{
									"reference_key": "roles",
									"role_name":     "payments-service",
									"source_ref":    "git+https://github.com/myorg/payments-service.git",
								},
							},
						},
					},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			evidence := DiscoverEvidence(tc.envelopes, catalog)
			if len(evidence) != 1 {
				t.Fatalf("len = %d, want 1", len(evidence))
			}
			if evidence[0].EvidenceKind != EvidenceKindAnsibleRoleReference {
				t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindAnsibleRoleReference)
			}
			if evidence[0].RelationshipType != RelDependsOn {
				t.Fatalf("type = %q, want %q", evidence[0].RelationshipType, RelDependsOn)
			}
			if evidence[0].TargetRepoID != "repo-payments" {
				t.Fatalf("target = %q, want repo-payments", evidence[0].TargetRepoID)
			}
		})
	}
}

func TestDiscoverAnsibleImportPlaybookEvidenceStaysOnPlaybooks(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	cases := []struct {
		name      string
		envelopes []facts.Envelope
	}{
		{
			name: "raw content fallback",
			envelopes: []facts.Envelope{
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"artifact_type": "ansible_playbook",
						"relative_path": "playbooks/site.yml",
						"content": `- hosts: all
  import_playbook: payments-service.yml
`,
					},
				},
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"artifact_type": "ansible_inventory",
						"relative_path": "inventories/prod.yml",
						"content": `all:
  vars:
    import_playbook: payments-service.yml
`,
					},
				},
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"artifact_type": "ansible_vars",
						"relative_path": "group_vars/all.yml",
						"content": `import_playbook: payments-service.yml
`,
					},
				},
			},
		},
		{
			name: "structured parsed_file_data",
			envelopes: []facts.Envelope{
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"artifact_type": "ansible_playbook",
						"relative_path": "playbooks/site.yml",
						"parsed_file_data": map[string]any{
							"ansible_playbook_imports": []any{"payments-service.yml"},
						},
					},
				},
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"artifact_type": "ansible_inventory",
						"relative_path": "inventories/prod.yml",
						"parsed_file_data": map[string]any{
							"ansible_playbook_imports": []any{"payments-service.yml"},
						},
					},
				},
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"artifact_type": "ansible_vars",
						"relative_path": "group_vars/all.yml",
						"parsed_file_data": map[string]any{
							"ansible_playbook_imports": []any{"payments-service.yml"},
						},
					},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			evidence := DiscoverEvidence(tc.envelopes, catalog)
			if len(evidence) != 1 {
				t.Fatalf("len = %d, want 1", len(evidence))
			}
			if evidence[0].EvidenceKind != EvidenceKindAnsibleRoleReference {
				t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindAnsibleRoleReference)
			}
			if evidence[0].RelationshipType != RelDependsOn {
				t.Fatalf("type = %q, want %q", evidence[0].RelationshipType, RelDependsOn)
			}
			if evidence[0].TargetRepoID != "repo-payments" {
				t.Fatalf("target = %q, want repo-payments", evidence[0].TargetRepoID)
			}
			if got, want := evidence[0].Details["reference_key"], "import_playbook"; got != want {
				t.Fatalf("reference_key = %#v, want %#v", got, want)
			}
			if got, want := evidence[0].Details["source_ref"], "payments-service.yml"; got != want {
				t.Fatalf("source_ref = %#v, want %#v", got, want)
			}
			if got, want := evidence[0].Details["path"], "playbooks/site.yml"; got != want {
				t.Fatalf("path = %#v, want %#v", got, want)
			}
			if got, want := evidence[0].Details["first_party_ref_kind"], "ansible_import_playbook"; got != want {
				t.Fatalf("first_party_ref_kind = %#v, want %#v", got, want)
			}
			if got, want := evidence[0].Details["first_party_ref_name"], "payments-service"; got != want {
				t.Fatalf("first_party_ref_name = %#v, want %#v", got, want)
			}
		})
	}
}

func TestIsNonAnsibleYAMLDocumentRecognizesKustomizeWithoutKind(t *testing.T) {
	t.Parallel()

	doc := map[string]any{
		"apiVersion": "kustomize.config.k8s.io/v1beta1",
		"resources":  []any{"base"},
	}
	if !isNonAnsibleYAMLDocument(doc) {
		t.Fatal("isNonAnsibleYAMLDocument() = false, want true for kustomize.config.k8s.io/* without kind")
	}

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-ops",
			Payload: map[string]any{
				"relative_path": "roles/infra/files/overlay.yaml",
				"content":       "apiVersion: kustomize.config.k8s.io/v1beta1\nresources:\n  - payments-service\n",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}
	for _, ev := range DiscoverEvidence(envelopes, catalog) {
		if ev.EvidenceKind == EvidenceKindAnsibleRoleReference {
			t.Fatalf("Kustomize overlay without kind leaked Ansible evidence: %+v", ev)
		}
	}
}

func TestDiscoverAnsibleStructuredPreferredSuppressesRawFallback(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-decoy", Aliases: []string{"decoy-raw-role"}},
	}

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
							"source_ref":    "git+https://github.com/myorg/payments-service.git",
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
    - role: payments-service
      src: git+https://github.com/myorg/payments-service.git
    - role: decoy-raw-role
      src: git+https://github.com/myorg/decoy-raw-role.git
`,
			},
		},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("expected exactly 1 structured Ansible evidence fact (raw fallback suppressed), got %d: %+v", len(evidence), evidence)
	}
	if evidence[0].TargetRepoID != "repo-payments" {
		t.Fatalf("target = %q, want repo-payments", evidence[0].TargetRepoID)
	}
}

// TestAnsiblePlatformPlaybooksB7FixtureResolves guards the B-7 corpus fixtures
// tests/fixtures/ecosystems/ansible-platform-playbooks and ansible-shared-roles
// against drift. It reads the committed playbook and exercises both:
//   - real eshu-parser v0.4.0-shaped file fact (variables + iac_runtime_evidence
//     only, no structured ansible_role_references) plus sibling content fact, and
//   - content-only fact,
//
// asserting the role reference resolves to the in-corpus ansible-shared-roles
// repository as a DEPENDS_ON edge carrying ANSIBLE_ROLE_REFERENCE evidence.
func TestAnsiblePlatformPlaybooksB7FixtureResolves(t *testing.T) {
	t.Parallel()

	playbookPath := filepath.Join("..", "..", "..", "tests", "fixtures", "ecosystems",
		"ansible-platform-playbooks", "playbooks", "site.yml")
	content, err := os.ReadFile(playbookPath)
	if err != nil {
		t.Fatalf("read B-7 ansible fixture: %v", err)
	}

	catalog := []CatalogEntry{
		{RepoID: "ansible-shared-roles", Aliases: []string{"ansible-shared-roles"}},
	}

	cases := []struct {
		name      string
		envelopes []facts.Envelope
	}{
		{
			name: "eshu-parser v0.4.0 file fact plus sibling content fact",
			envelopes: []facts.Envelope{
				{
					FactKind: "file",
					ScopeID:  "ansible-platform-playbooks",
					Payload: map[string]any{
						"relative_path": "playbooks/site.yml",
						"parsed_file_data": map[string]any{
							"lang":         "yaml",
							"iac_relevant": true,
							"variables": []any{
								map[string]any{"name": "hosts", "value": "platform"},
							},
							"iac_runtime_evidence": map[string]any{
								"State": "parsed_empty",
							},
						},
					},
				},
				{
					FactKind: "content",
					ScopeID:  "ansible-platform-playbooks",
					Payload: map[string]any{
						"relative_path": "playbooks/site.yml",
						"content":       string(content),
					},
				},
			},
		},
		{
			name: "content-only fact",
			envelopes: []facts.Envelope{
				{
					FactKind: "content",
					ScopeID:  "ansible-platform-playbooks",
					Payload: map[string]any{
						"relative_path": "playbooks/site.yml",
						"content":       string(content),
					},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			evidence := DiscoverEvidence(tc.envelopes, catalog)

			var roleEvidence *EvidenceFact
			for i := range evidence {
				if evidence[i].EvidenceKind == EvidenceKindAnsibleRoleReference &&
					evidence[i].TargetRepoID == "ansible-shared-roles" {
					roleEvidence = &evidence[i]
					break
				}
			}
			if roleEvidence == nil {
				t.Fatalf("fixture produced no ANSIBLE_ROLE_REFERENCE evidence resolving to ansible-shared-roles; got %+v", evidence)
			}
			if roleEvidence.RelationshipType != RelDependsOn {
				t.Fatalf("evidence relationship = %q, want %q", roleEvidence.RelationshipType, RelDependsOn)
			}

			_, resolved := Resolve(evidence, nil, 0)
			found := false
			for _, r := range resolved {
				if r.RelationshipType == RelDependsOn &&
					r.SourceRepoID == "ansible-platform-playbooks" &&
					r.TargetRepoID == "ansible-shared-roles" {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("fixture did not resolve a DEPENDS_ON ansible-platform-playbooks -> ansible-shared-roles; resolved=%+v", resolved)
			}
		})
	}
}

// TestDiscoverChefEvidencePerDeclaration locks the per-`cookbook` block parser: a
// Supermarket-only cookbook that precedes a git-backed cookbook must not steal
// the later cookbook's git source (the cross-line-bleed regression), the git
// cookbook's name must be attributed correctly, and a Supermarket-only cookbook
// must never produce an edge.
func TestDiscoverChefEvidencePerDeclaration(t *testing.T) {
	t.Parallel()

	content := "source 'https://supermarket.chef.io'\n\n" +
		"cookbook 'nginx', '~> 12.0'\n\n" +
		"cookbook 'acme-base',\n  git: 'https://github.com/acme/deployable-source',\n  branch: 'main'\n"

	matcher := newCatalogMatcher([]CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	})
	evidence := discoverChefEvidence("chef-cookbooks", "Berksfile", content,
		matcher, map[evidenceKey]struct{}{})

	if len(evidence) != 1 {
		t.Fatalf("expected exactly 1 evidence fact (supermarket-only cookbook must not resolve), got %d: %+v", len(evidence), evidence)
	}
	got := evidence[0]
	if got.EvidenceKind != EvidenceKindChefCookbookDependency {
		t.Fatalf("evidence kind = %q, want %q", got.EvidenceKind, EvidenceKindChefCookbookDependency)
	}
	if got.TargetRepoID != "deployable-source" {
		t.Fatalf("target = %q, want deployable-source", got.TargetRepoID)
	}
	// The git source belongs to acme-base, not the preceding supermarket-only nginx.
	if name, _ := got.Details["cookbook_name"].(string); name != "acme-base" {
		t.Fatalf("cookbook_name = %q, want acme-base (cross-line bleed from nginx)", name)
	}
}

// TestDiscoverChefEvidenceIgnoresCommentedGitSource locks that a commented or
// disabled git source never fabricates a DEPENDS_ON edge: only a live `cookbook`
// git declaration resolves.
func TestDiscoverChefEvidenceIgnoresCommentedGitSource(t *testing.T) {
	t.Parallel()

	content := "cookbook 'nginx', '~> 12.0'\n" +
		"  # example: pin to an internal fork\n" +
		"  # git: 'https://github.com/acme/deployable-source'\n\n" +
		"cookbook 'acme-tools', '2.1.0' # supermarket cookbook, no git source\n"

	matcher := newCatalogMatcher([]CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	})
	evidence := discoverChefEvidence("chef-cookbooks", "Berksfile", content,
		matcher, map[evidenceKey]struct{}{})

	if len(evidence) != 0 {
		t.Fatalf("commented/disabled git source must not produce evidence, got %d: %+v", len(evidence), evidence)
	}
}

// TestChefCookbooksB7FixtureResolves guards the B-7 corpus fixture
// tests/fixtures/ecosystems/chef-cookbooks against drift. It reads the committed
// Berksfile, runs the same discovery+resolution the pipeline runs, and asserts
// the Chef cookbook git source resolves to the in-corpus deployable-source
// repository as a DEPENDS_ON edge carrying CHEF_COOKBOOK_DEPENDENCY evidence. The
// golden-corpus gate's rc-33 asserts the same edge on the real graph backend,
// filtered by that evidence kind; this test is the fast, Docker-free proof that
// the fixture content actually produces the edge the gate requires.
func TestChefCookbooksB7FixtureResolves(t *testing.T) {
	t.Parallel()

	fixturePath := filepath.Join("..", "..", "..", "tests", "fixtures", "ecosystems",
		"chef-cookbooks", "Berksfile")
	content, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read B-7 chef fixture: %v", err)
	}

	envelopes := []facts.Envelope{
		{
			ScopeID: "chef-cookbooks",
			Payload: map[string]any{
				"relative_path": "Berksfile",
				"content":       string(content),
			},
		},
	}
	// The in-corpus target. The gate synthesises the deployable-source remote as
	// github.com/acme/deployable-source, so its catalog alias is the slug.
	catalog := []CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var chefEvidence *EvidenceFact
	for i := range evidence {
		if evidence[i].EvidenceKind == EvidenceKindChefCookbookDependency &&
			evidence[i].TargetRepoID == "deployable-source" {
			chefEvidence = &evidence[i]
			break
		}
	}
	if chefEvidence == nil {
		t.Fatalf("fixture produced no CHEF_COOKBOOK_DEPENDENCY evidence resolving to deployable-source; got %+v", evidence)
	}
	if chefEvidence.RelationshipType != RelDependsOn {
		t.Fatalf("evidence relationship = %q, want %q", chefEvidence.RelationshipType, RelDependsOn)
	}

	_, resolved := Resolve(evidence, nil, 0)
	found := false
	for _, r := range resolved {
		if r.RelationshipType == RelDependsOn &&
			r.SourceRepoID == "chef-cookbooks" &&
			r.TargetRepoID == "deployable-source" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fixture did not resolve a DEPENDS_ON chef-cookbooks -> deployable-source; resolved=%+v", resolved)
	}
}

// TestDiscoverPuppetEvidencePerDeclaration locks the per-`mod` block parser: a
// forge-only module that precedes a git-backed module must not steal the later
// module's git source (the cross-line-bleed regression), the git module's name
// must be attributed correctly, and a forge-only module must never produce an
// edge.
func TestDiscoverPuppetEvidencePerDeclaration(t *testing.T) {
	t.Parallel()

	content := "forge 'https://forge.puppet.com'\n\n" +
		"mod 'puppetlabs-stdlib', '9.4.0'\n\n" +
		"mod 'acme-base',\n  :git => 'https://github.com/acme/deployable-source',\n  :ref => 'v1.0.0'\n"

	matcher := newCatalogMatcher([]CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	})
	evidence := discoverPuppetEvidence("puppet-platform-modules", "Puppetfile", content,
		matcher, map[evidenceKey]struct{}{})

	if len(evidence) != 1 {
		t.Fatalf("expected exactly 1 evidence fact (forge-only module must not resolve), got %d: %+v", len(evidence), evidence)
	}
	got := evidence[0]
	if got.EvidenceKind != EvidenceKindPuppetModuleReference {
		t.Fatalf("evidence kind = %q, want %q", got.EvidenceKind, EvidenceKindPuppetModuleReference)
	}
	if got.TargetRepoID != "deployable-source" {
		t.Fatalf("target = %q, want deployable-source", got.TargetRepoID)
	}
	// The git source belongs to acme-base, not the preceding forge-only stdlib.
	if name, _ := got.Details["module_name"].(string); name != "acme-base" {
		t.Fatalf("module_name = %q, want acme-base (cross-line bleed from puppetlabs-stdlib)", name)
	}
}

// TestDiscoverPuppetEvidenceIgnoresCommentedGitSource locks that a commented or
// disabled git source never fabricates a DEPENDS_ON edge: only a live `mod` git
// declaration resolves.
func TestDiscoverPuppetEvidenceIgnoresCommentedGitSource(t *testing.T) {
	t.Parallel()

	content := "mod 'puppetlabs-stdlib', '9.4.0'\n" +
		"  # example: pin to an internal fork\n" +
		"  # :git => 'https://github.com/acme/deployable-source'\n\n" +
		"mod 'acme-tools', '2.1.0' # forge module, no git source\n"

	matcher := newCatalogMatcher([]CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	})
	evidence := discoverPuppetEvidence("puppet-platform-modules", "Puppetfile", content,
		matcher, map[evidenceKey]struct{}{})

	if len(evidence) != 0 {
		t.Fatalf("commented/disabled git source must not produce evidence, got %d: %+v", len(evidence), evidence)
	}
}

// TestPuppetPlatformModulesB7FixtureResolves guards the B-7 corpus fixture
// tests/fixtures/ecosystems/puppet-platform-modules against drift. It reads the
// committed Puppetfile, runs the same discovery+resolution the pipeline runs,
// and asserts the Puppet module git source resolves to the in-corpus
// deployable-source repository as a DEPENDS_ON edge carrying
// PUPPET_MODULE_REFERENCE evidence. The golden-corpus gate's rc-32 asserts the
// same edge on the real graph backend, filtered by that evidence kind; this test
// is the fast, Docker-free proof that the fixture content actually produces the
// edge the gate requires.
func TestPuppetPlatformModulesB7FixtureResolves(t *testing.T) {
	t.Parallel()

	fixturePath := filepath.Join("..", "..", "..", "tests", "fixtures", "ecosystems",
		"puppet-platform-modules", "Puppetfile")
	content, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read B-7 puppet fixture: %v", err)
	}

	envelopes := []facts.Envelope{
		{
			ScopeID: "puppet-platform-modules",
			Payload: map[string]any{
				"relative_path": "Puppetfile",
				"content":       string(content),
			},
		},
	}
	// The in-corpus target. The gate synthesises the deployable-source remote as
	// github.com/acme/deployable-source, so its catalog alias is the slug.
	catalog := []CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var puppetEvidence *EvidenceFact
	for i := range evidence {
		if evidence[i].EvidenceKind == EvidenceKindPuppetModuleReference &&
			evidence[i].TargetRepoID == "deployable-source" {
			puppetEvidence = &evidence[i]
			break
		}
	}
	if puppetEvidence == nil {
		t.Fatalf("fixture produced no PUPPET_MODULE_REFERENCE evidence resolving to deployable-source; got %+v", evidence)
	}
	if puppetEvidence.RelationshipType != RelDependsOn {
		t.Fatalf("evidence relationship = %q, want %q", puppetEvidence.RelationshipType, RelDependsOn)
	}

	_, resolved := Resolve(evidence, nil, 0)
	found := false
	for _, r := range resolved {
		if r.RelationshipType == RelDependsOn &&
			r.SourceRepoID == "puppet-platform-modules" &&
			r.TargetRepoID == "deployable-source" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fixture did not resolve a DEPENDS_ON puppet-platform-modules -> deployable-source; resolved=%+v", resolved)
	}
}

// TestDiscoverSaltEvidenceMultipleRemotes locks the gitfs_remotes parser across
// both entry shapes: a plain-URL scalar entry and a single-key map entry (URL as
// the first key) with per-remote options. Both in-catalog formula repositories
// must resolve, and an unmatched remote must not fabricate an edge.
func TestDiscoverSaltEvidenceMultipleRemotes(t *testing.T) {
	t.Parallel()

	content := "fileserver_backend:\n  - gitfs\n\n" +
		"gitfs_provider: pygit2\n\n" +
		"gitfs_remotes:\n" +
		"  - https://github.com/acme/deployable-source\n" +
		"  - https://github.com/acme/network-formulas:\n" +
		"      - root: salt\n" +
		"      - base: main\n" +
		"  - https://github.com/acme/unlisted-formula\n"

	matcher := newCatalogMatcher([]CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
		{RepoID: "network-formulas", Aliases: []string{"network-formulas"}},
	})
	evidence := discoverSaltEvidence("salt-formulas", "master.yaml", content,
		matcher, map[evidenceKey]struct{}{})

	if len(evidence) != 2 {
		t.Fatalf("expected exactly 2 evidence facts (unlisted remote must not resolve), got %d: %+v", len(evidence), evidence)
	}
	targets := map[string]bool{}
	for _, e := range evidence {
		if e.EvidenceKind != EvidenceKindSaltFormulaReference {
			t.Fatalf("evidence kind = %q, want %q", e.EvidenceKind, EvidenceKindSaltFormulaReference)
		}
		if e.RelationshipType != RelDependsOn {
			t.Fatalf("evidence relationship = %q, want %q", e.RelationshipType, RelDependsOn)
		}
		targets[e.TargetRepoID] = true
	}
	if !targets["deployable-source"] {
		t.Fatalf("plain-URL gitfs remote did not resolve to deployable-source: %+v", evidence)
	}
	if !targets["network-formulas"] {
		t.Fatalf("single-key map gitfs remote did not resolve to network-formulas: %+v", evidence)
	}
}

// TestDiscoverSaltEvidenceIgnoresNonGitfsConfig locks that a Salt config without
// a gitfs_remotes list — even one that mentions an in-catalog repository in an
// unrelated field — never fabricates a DEPENDS_ON edge.
func TestDiscoverSaltEvidenceIgnoresNonGitfsConfig(t *testing.T) {
	t.Parallel()

	content := "file_roots:\n  base:\n    - /srv/salt\n\n" +
		"# gitfs is not enabled; deployable-source appears only in a comment\n" +
		"pillar_roots:\n  base:\n    - /srv/pillar\n"

	matcher := newCatalogMatcher([]CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	})
	evidence := discoverSaltEvidence("salt-formulas", "minion.yaml", content,
		matcher, map[evidenceKey]struct{}{})

	if len(evidence) != 0 {
		t.Fatalf("a config with no gitfs_remotes must not produce evidence, got %d: %+v", len(evidence), evidence)
	}
}

// TestIsSaltGitfsArtifact locks the content-based detection probe: only a
// TOP-LEVEL gitfs_remotes mapping key triggers Salt routing, so a Compose /
// GitHub Actions / other YAML file that merely mentions the string in a comment,
// a value, or a nested field is not misrouted to the Salt emitter (review #4030).
func TestIsSaltGitfsArtifact(t *testing.T) {
	t.Parallel()

	positives := []string{
		"gitfs_remotes:\n  - https://github.com/acme/x\n",
		"file_roots:\n  base:\n    - /srv/salt\ngitfs_remotes:\n  - https://github.com/acme/x\n",
	}
	for _, content := range positives {
		if !isSaltGitfsArtifact(content) {
			t.Fatalf("expected top-level gitfs_remotes to be detected as a Salt artifact: %q", content)
		}
	}

	negatives := map[string]string{
		"no gitfs_remotes":   "file_roots:\n  base:\n    - /srv/salt\n",
		"comment mention":    "services:\n  web:\n    image: nginx\n# gitfs_remotes is unrelated here\n",
		"nested key":         "env:\n  gitfs_remotes: not-a-salt-top-level-key\n",
		"value mention":      "steps:\n  - run: echo gitfs_remotes\n",
		"indented gitfs key": "  gitfs_remotes:\n    - https://github.com/acme/x\n",
	}
	for name, content := range negatives {
		if isSaltGitfsArtifact(content) {
			t.Fatalf("%s: non-top-level gitfs_remotes mention must NOT be detected as a Salt artifact: %q", name, content)
		}
	}
}

// TestSaltFormulasB7FixtureResolves guards the B-7 corpus fixture
// tests/fixtures/ecosystems/salt-formulas against drift. It reads the committed
// Salt master config, runs the same discovery+resolution the pipeline runs, and
// asserts the Salt gitfs formula source resolves to the in-corpus
// deployable-source repository as a DEPENDS_ON edge carrying SALT_FORMULA_REFERENCE
// evidence. The golden-corpus gate's rc-36 asserts the same edge on the real
// graph backend, filtered by that evidence kind; this test is the fast,
// Docker-free proof that the fixture content actually produces the edge the gate
// requires.
func TestSaltFormulasB7FixtureResolves(t *testing.T) {
	t.Parallel()

	fixturePath := filepath.Join("..", "..", "..", "tests", "fixtures", "ecosystems",
		"salt-formulas", "master.yaml")
	content, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read B-7 salt fixture: %v", err)
	}

	envelopes := []facts.Envelope{
		{
			ScopeID: "salt-formulas",
			Payload: map[string]any{
				"relative_path": "master.yaml",
				"content":       string(content),
			},
		},
	}
	// The in-corpus target. The gate synthesises the deployable-source remote as
	// github.com/acme/deployable-source, so its catalog alias is the slug.
	catalog := []CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var saltEvidence *EvidenceFact
	for i := range evidence {
		if evidence[i].EvidenceKind == EvidenceKindSaltFormulaReference &&
			evidence[i].TargetRepoID == "deployable-source" {
			saltEvidence = &evidence[i]
			break
		}
	}
	if saltEvidence == nil {
		t.Fatalf("fixture produced no SALT_FORMULA_REFERENCE evidence resolving to deployable-source; got %+v", evidence)
	}
	if saltEvidence.RelationshipType != RelDependsOn {
		t.Fatalf("evidence relationship = %q, want %q", saltEvidence.RelationshipType, RelDependsOn)
	}

	_, resolved := Resolve(evidence, nil, 0)
	found := false
	for _, r := range resolved {
		if r.RelationshipType == RelDependsOn &&
			r.SourceRepoID == "salt-formulas" &&
			r.TargetRepoID == "deployable-source" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fixture did not resolve a DEPENDS_ON salt-formulas -> deployable-source; resolved=%+v", resolved)
	}
}

func TestDiscoverPackerAnsibleAndBaseAMIEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-payments-ami",
			Payload: map[string]any{
				"relative_path": "packer/payments.pkr.hcl",
				"parsed_file_data": map[string]any{
					"packer_metadata": map[string]any{
						"sources": []any{
							map[string]any{
								"type":                   "amazon-ebs",
								"name":                   "payments",
								"source_ami_filter_name": "golden-base-ami-*",
							},
						},
						"ansible_playbooks": []any{
							map[string]any{
								"playbook_file": "playbooks/payments-ansible.yml",
							},
						},
					},
				},
			},
		},
		{
			ScopeID: "repo-web-ami",
			Payload: map[string]any{
				"relative_path": "packer/web.pkr.json",
				"parsed_file_data": map[string]any{
					"packer_metadata": map[string]any{
						"sources": []any{
							map[string]any{
								"type":                   "amazon-ebs",
								"source_ami_filter_name": "golden-base-ami-*",
							},
						},
						"ansible_playbooks": []any{
							map[string]any{
								"playbook_file": "playbooks/payments-ansible.yml",
							},
						},
					},
				},
			},
		},
	}

	catalog := []CatalogEntry{
		{RepoID: "repo-base-ami", Aliases: []string{"golden-base-ami"}},
		{RepoID: "repo-payments-ansible", Aliases: []string{"payments-ansible"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var hclAMI, hclPlaybook, jsonAMI, jsonPlaybook bool
	for _, ev := range evidence {
		if ev.RelationshipType != RelDependsOn {
			t.Errorf("unexpected relationship type %q on %+v", ev.RelationshipType, ev)
		}
		switch {
		case ev.SourceRepoID == "repo-payments-ami" && ev.EvidenceKind == EvidenceKindPackerBaseAMI && ev.TargetRepoID == "repo-base-ami":
			hclAMI = true
		case ev.SourceRepoID == "repo-payments-ami" && ev.EvidenceKind == EvidenceKindPackerAnsiblePlaybook && ev.TargetRepoID == "repo-payments-ansible":
			hclPlaybook = true
		case ev.SourceRepoID == "repo-web-ami" && ev.EvidenceKind == EvidenceKindPackerBaseAMI && ev.TargetRepoID == "repo-base-ami":
			jsonAMI = true
		case ev.SourceRepoID == "repo-web-ami" && ev.EvidenceKind == EvidenceKindPackerAnsiblePlaybook && ev.TargetRepoID == "repo-payments-ansible":
			jsonPlaybook = true
		}
	}
	if !hclAMI || !hclPlaybook || !jsonAMI || !jsonPlaybook {
		t.Fatalf("missing Packer evidence hclAMI=%v hclPlaybook=%v jsonAMI=%v jsonPlaybook=%v; got=%+v", hclAMI, hclPlaybook, jsonAMI, jsonPlaybook, evidence)
	}
}

func TestDiscoverPackerWithoutParsedMetadataEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-payments-ami",
			Payload: map[string]any{
				"relative_path": "packer/payments.pkr.hcl",
				"content": `source "amazon-ebs" "payments" {
  source_ami_filter {
    filters = { name = "golden-base-ami-*" }
  }
}
build {
  sources = ["source.amazon-ebs.payments"]
  provisioner "ansible" {
    playbook_file = "playbooks/payments-ansible.yml"
  }
}
`,
			},
		},
		{
			ScopeID: "repo-web-ami",
			Payload: map[string]any{
				"relative_path": "packer/web.pkr.json",
				"content": `{
  "builders": [{ "type": "amazon-ebs", "source_ami_filter": { "filters": { "name": "golden-base-ami-*" } } }],
  "provisioners": [{ "type": "ansible", "playbook_file": "playbooks/payments-ansible.yml" }]
}`,
			},
		},
	}

	catalog := []CatalogEntry{
		{RepoID: "repo-base-ami", Aliases: []string{"golden-base-ami"}},
		{RepoID: "repo-payments-ansible", Aliases: []string{"payments-ansible"}},
	}

	if evidence := DiscoverEvidence(envelopes, catalog); len(evidence) != 0 {
		t.Fatalf("expected zero Packer evidence when parsed_file_data.packer_metadata is absent, got %+v", evidence)
	}
}

func TestIsPackerArtifactPredicates(t *testing.T) {
	t.Parallel()

	if !isPackerArtifact("", "packer/app.pkr.hcl", nil, "", nil) {
		t.Fatal("expected .pkr.hcl path to be detected as Packer artifact")
	}
	if !isPackerArtifact("", "packer/app.pkr.json", nil, "", nil) {
		t.Fatal("expected .pkr.json path to be detected as Packer artifact")
	}
	if !isPackerArtifact("", "packer/template.json", nil, `{"builders":[{"type":"amazon-ebs"}]}`, nil) {
		t.Fatal("expected JSON document with known Packer builder to be detected as Packer artifact")
	}
	if isPackerArtifact("", "package.json", nil, `{"builders":[{"type":"amazon-ebs"}]}`, nil) {
		t.Fatal("expected excluded package.json not to be detected as Packer artifact")
	}
	if isPackerArtifact("", "config/app.json", nil, `{"name":"web"}`, nil) {
		t.Fatal("expected non-Packer JSON not to be detected as Packer artifact")
	}
}

func TestDiscoverAnsibleRoleTasksAndMetaDependenciesAndVaultSafety(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-java-role", Aliases: []string{"shared-java-role"}},
		{RepoID: "repo-tomcat-role", Aliases: []string{"shared-tomcat-role"}},
	}

	cases := []struct {
		name      string
		envelopes []facts.Envelope
	}{
		{
			name: "raw content fallback",
			envelopes: []facts.Envelope{
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"relative_path": "roles/app/tasks/main.yml",
						"content": `- name: Include shared runtime role
  ansible.builtin.include_role:
    name: shared-java-role
`,
					},
				},
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"relative_path": "roles/app/meta/main.yml",
						"content": `dependencies:
  - role: shared-tomcat-role
    src: git+https://github.com/myorg/shared-tomcat-role.git
`,
					},
				},
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"relative_path": "group_vars/prod.yml",
						"content":       "$ANSIBLE_VAULT;1.1;AES256\n3132333435363738\n",
					},
				},
			},
		},
		{
			name: "structured parsed_file_data",
			envelopes: []facts.Envelope{
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"relative_path": "roles/app/tasks/main.yml",
						"parsed_file_data": map[string]any{
							"ansible_role_references": []any{
								map[string]any{
									"reference_key": "ansible.builtin.include_role",
									"role_name":     "shared-java-role",
									"source_ref":    "shared-java-role",
								},
							},
						},
					},
				},
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"relative_path": "roles/app/meta/main.yml",
						"parsed_file_data": map[string]any{
							"ansible_metadata": map[string]any{
								"dependencies": []any{
									map[string]any{
										"role": "shared-tomcat-role",
										"src":  "git+https://github.com/myorg/shared-tomcat-role.git",
									},
								},
							},
						},
					},
				},
				{
					ScopeID: "repo-ops",
					Payload: map[string]any{
						"relative_path": "group_vars/prod.yml",
						"content":       "$ANSIBLE_VAULT;1.1;AES256\n3132333435363738\n",
						"parsed_file_data": map[string]any{
							"ansible_vault": true,
						},
					},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			evidence := DiscoverEvidence(tc.envelopes, catalog)
			var gotJava, gotTomcat bool
			for _, ev := range evidence {
				if ev.EvidenceKind == EvidenceKindAnsibleRoleReference && ev.TargetRepoID == "repo-java-role" {
					gotJava = true
				}
				if ev.EvidenceKind == EvidenceKindAnsibleRoleReference && ev.TargetRepoID == "repo-tomcat-role" {
					gotTomcat = true
				}
			}
			if !gotJava || !gotTomcat {
				t.Fatalf("missing role evidence java=%v tomcat=%v; got=%+v", gotJava, gotTomcat, evidence)
			}
		})
	}
}

func TestPackerHCLIsNotTerraformArtifact(t *testing.T) {
	t.Parallel()

	if isTerraformArtifact("", "packer/app.pkr.hcl") {
		t.Fatal("isTerraformArtifact(packer/app.pkr.hcl) = true, want false")
	}
	if isTerraformArtifact("", "packer/prod.pkrvars.hcl") {
		t.Fatal("isTerraformArtifact(packer/prod.pkrvars.hcl) = true, want false")
	}
}

func TestAnsiblePathDoesNotHijackPackerTerraformHelmAndHandlesBOMVault(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-ami",
			Payload: map[string]any{
				"artifact_type": "ansible_playbook",
				"relative_path": "playbooks/packer/payments.pkr.hcl",
				"parsed_file_data": map[string]any{
					"packer_metadata": map[string]any{
						"sources": []any{
							map[string]any{
								"type":                   "amazon-ebs",
								"name":                   "payments",
								"source_ami_filter_name": "golden-base-ami-*",
							},
						},
						"ansible_playbooks": []any{
							map[string]any{
								"playbook_file": "playbooks/payments-ansible.yml",
							},
						},
					},
				},
			},
		},
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "ansible_role",
				"relative_path": "roles/infra/files/main.tf",
				"content": `module "vpc" {
  source = "git::https://github.com/acme/shared-vpc.git"
}`,
			},
		},
		{
			ScopeID: "repo-app",
			Payload: map[string]any{
				"artifact_type": "ansible_role",
				"relative_path": "roles/app/files/Chart.yaml",
				"content":       "apiVersion: v2\nname: app\ndependencies:\n  - name: shared-chart\n    repository: shared-chart-repo\n",
			},
		},
		{
			ScopeID: "repo-bom",
			Payload: map[string]any{
				"artifact_type": "ansible_vars",
				"relative_path": "group_vars/bom.yml",
				"content":       "\xef\xbb\xbf$ANSIBLE_VAULT;1.1;AES256\n31323334\n",
			},
		},
		{
			ScopeID: "repo-sam",
			Payload: map[string]any{
				"artifact_type": "ansible_role",
				"relative_path": "roles/infra/files/sam.yaml",
				"content":       "Transform: AWS::Serverless-2016-10-31\nResources:\n  Fn:\n    Type: AWS::Serverless::Function\n",
			},
		},
	}

	catalog := []CatalogEntry{
		{RepoID: "repo-base-ami", Aliases: []string{"golden-base-ami"}},
		{RepoID: "repo-payments-ansible", Aliases: []string{"payments-ansible"}},
		{RepoID: "repo-shared-vpc", Aliases: []string{"shared-vpc"}},
		{RepoID: "repo-shared-chart", Aliases: []string{"shared-chart-repo"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	var gotPackerAMI, gotPackerPB, gotTF, gotHelm bool
	for _, ev := range evidence {
		switch {
		case ev.SourceRepoID == "repo-ami" && ev.EvidenceKind == EvidenceKindPackerBaseAMI && ev.TargetRepoID == "repo-base-ami":
			gotPackerAMI = true
		case ev.SourceRepoID == "repo-ami" && ev.EvidenceKind == EvidenceKindPackerAnsiblePlaybook && ev.TargetRepoID == "repo-payments-ansible":
			gotPackerPB = true
		case ev.SourceRepoID == "repo-infra" && ev.EvidenceKind == EvidenceKindTerraformModuleSource && ev.TargetRepoID == "repo-shared-vpc":
			gotTF = true
		case ev.SourceRepoID == "repo-app" && ev.EvidenceKind == EvidenceKindHelmChart && ev.TargetRepoID == "repo-shared-chart":
			gotHelm = true
		case ev.SourceRepoID == "repo-bom" || ev.SourceRepoID == "repo-sam":
			t.Fatalf("unexpected evidence from BOM vault or SAM template: %+v", ev)
		}
	}
	if !gotPackerAMI || !gotPackerPB || !gotTF || !gotHelm {
		t.Fatalf("missing non-Ansible evidence packerAMI=%v packerPB=%v tf=%v helm=%v; got=%+v", gotPackerAMI, gotPackerPB, gotTF, gotHelm, evidence)
	}
}

func TestDiscoverPackerEvidenceLogsMalformedTemplates(t *testing.T) {
	logBuf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-ami",
			Payload: map[string]any{
				"relative_path": "packer/legacy-broken.json",
				"content":       `{"builders": [`,
			},
		},
	}

	evidence, stats := DiscoverEvidenceWithStats(envelopes, nil)
	if len(evidence) != 0 {
		t.Fatalf("len(evidence) = %d, want 0 for malformed templates", len(evidence))
	}
	if got, want := stats.PackerParseErrors.JSON, 1; got != want {
		t.Fatalf("stats.PackerParseErrors.JSON = %d, want %d", got, want)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "packer/legacy-broken.json") {
		t.Fatalf("expected structured WARN log mentioning %q, got %q", "packer/legacy-broken.json", logged)
	}
}
