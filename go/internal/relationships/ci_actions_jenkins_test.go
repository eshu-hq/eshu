// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	ghactionsref "github.com/eshu-hq/eshu/go/internal/contract/actions/ref"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/testutil/recorded"
	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

// ghaRefPinParityFixtureYAML is the both-paths-agree regression tripwire
// fixture for issue #5372. It is duplicated BYTE-FOR-BYTE in
// go/internal/query/github_actions_ref_pin_parity_test.go
// (ghaRefPinParityFixtureYAML there). The two packages do not import each
// other (go/internal/relationships and go/internal/query are independent
// leaves), so this is fed to discoverGitHubActionsEvidence here and to
// extractGitHubActionsDependencyRefs in the query package's twin test; both
// must derive the identical (slug, ref_value, pinned) triple set from it,
// asserted here and there against ghaRefPinParityExpected. If a future change
// makes ONE package's ref-splitting diverge from ghactionsref while the other
// still agrees with it, only that package's test fails -- which is the
// signal that the two paths have silently diverged. Keep both copies in sync
// when the fixture changes.
const ghaRefPinParityFixtureYAML = `name: CI
on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: octo-org/octo-action@a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2
      - uses: octo-org/mutable-action@main
  deploy:
    uses: octo-org/octo-repo/.github/workflows/deploy.yml@v2
`

// ghaRefPin is one (slug, ref_value) pair the parity fixture must yield,
// alongside its Pinned() classification. Duplicated in the query package's
// twin test -- see ghaRefPinParityFixtureYAML's doc comment.
type ghaRefPin struct {
	slug     string
	refValue string
	pinned   bool
}

func (p ghaRefPin) key() string { return p.slug + "@" + p.refValue }

// ghaRefPinParityExpected is the fixed (slug, ref_value, pinned) triple set
// both discovery paths must derive from ghaRefPinParityFixtureYAML. Duplicated
// in the query package's twin test.
var ghaRefPinParityExpected = []ghaRefPin{
	{slug: "octo-org/octo-action", refValue: "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2", pinned: true},
	{slug: "octo-org/mutable-action", refValue: "main", pinned: false},
	{slug: "octo-org/octo-repo", refValue: "v2", pinned: false},
}

func sortedGHARefPins(pins []ghaRefPin) []ghaRefPin {
	sorted := append([]ghaRefPin(nil), pins...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].key() < sorted[j].key() })
	return sorted
}

// TestGitHubActionsRefPinParity_RelationshipsPath proves the
// relationships-package discovery path (discoverGitHubActionsEvidence, driven
// through the real exported DiscoverEvidence entry point) derives the fixed
// (slug, ref_value, pinned) triple set from the shared parity fixture. See
// ghaRefPinParityFixtureYAML's doc comment for the both-paths-agree contract
// this enforces with the query package's twin test.
func TestGitHubActionsRefPinParity_RelationshipsPath(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "github_actions_workflow",
				"relative_path": ".github/workflows/ci.yaml",
				"content":       ghaRefPinParityFixtureYAML,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-octo-action", Aliases: []string{"octo-action"}},
		{RepoID: "repo-mutable-action", Aliases: []string{"mutable-action"}},
		{RepoID: "repo-octo-repo", Aliases: []string{"octo-repo"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var got []ghaRefPin
	for _, fact := range evidence {
		switch fact.EvidenceKind {
		case EvidenceKindGitHubActionsActionRepository:
			slug, _ := fact.Details["action_repo"].(string)
			refValue, _ := fact.Details["action_ref_name"].(string)
			got = append(got, ghaRefPin{slug: slug, refValue: refValue, pinned: ghactionsref.Pinned(refValue)})
		case EvidenceKindGitHubActionsReusableWorkflow:
			slug, _ := fact.Details["workflow_repo"].(string)
			refValue, _ := fact.Details["workflow_ref_name"].(string)
			got = append(got, ghaRefPin{slug: slug, refValue: refValue, pinned: ghactionsref.Pinned(refValue)})
		}
	}

	gotSorted := sortedGHARefPins(got)
	wantSorted := sortedGHARefPins(ghaRefPinParityExpected)
	if len(gotSorted) != len(wantSorted) {
		t.Fatalf("relationships path triple count = %d, want %d\ngot:  %#v\nwant: %#v", len(gotSorted), len(wantSorted), gotSorted, wantSorted)
	}
	for i := range gotSorted {
		if gotSorted[i] != wantSorted[i] {
			t.Errorf("relationships path triple[%d] = %+v, want %+v", i, gotSorted[i], wantSorted[i])
		}
	}
}

// TestReusableWorkflowRepoRefMatchesPreConsolidationBehavior is issue #5526's
// differential proof for reusableWorkflowRepoRef: every want value below was
// captured by running the pre-#5526 standalone implementation this function
// used to contain (before it became a one-line delegate to
// ghactionsref.ReusableWorkflowRepo) over this exact input table. A failure
// here means the delegated path silently diverged from the edge-target slug
// this package emitted before the refactor.
func TestReusableWorkflowRepoRefMatchesPreConsolidationBehavior(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		value string
		want  string
	}{
		{name: "remote reusable workflow", value: "myorg/deployment-helm/.github/workflows/deploy.yaml@main", want: "myorg/deployment-helm"},
		{name: "remote reusable workflow, another repo", value: "octo-org/octo-repo/.github/workflows/build.yml@main", want: "octo-org/octo-repo"},
		{name: "bare .github with no further path segment", value: "owner/repo/.github@ref", want: "owner/repo"},
		{name: "path not under .github is rejected", value: "owner/repo/somepath/build.yml@main", want: ""},
		{name: "local reusable workflow (./ prefix)", value: "./.github/workflows/build.yml@main", want: ""},
		{name: "./-prefixed value whose remainder is not .github", value: "./repo/.github/workflows/build.yml@main", want: ""},
		{name: "bare owner/repo with no path segment", value: "owner/repo@main", want: ""},
		{name: "blank", value: "", want: ""},
		{name: "whitespace only", value: "   ", want: ""},
		{name: "bare .github path with no owner/repo", value: ".github/workflows/verify.yaml@main", want: ""},
		{name: "false .github prefix trap (.githubfoo)", value: "owner/repo/.githubfoo/workflows/x.yml@main", want: ""},
		{name: "two-segment action ref is not reusable-workflow-shaped", value: "actions/checkout@v4", want: ""},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := reusableWorkflowRepoRef(tc.value); got != tc.want {
				t.Errorf("reusableWorkflowRepoRef(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

// TestGithubActionsActionRepoRefMatchesPreConsolidationBehavior is issue
// #5526's differential proof for githubActionsActionRepoRef, INCLUDING the
// preserved ref-retention quirk for a plain two-segment "owner/repo@ref"
// value (want carries the "@ref" suffix verbatim -- see
// ghactionsref.ActionRepo's doc comment for why this is kept, not fixed, by
// a behavior-preserving refactor). Every want value was captured by running
// the pre-#5526 standalone implementation over this exact input table.
func TestGithubActionsActionRepoRefMatchesPreConsolidationBehavior(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		value string
		want  string
	}{
		{
			name:  "two-segment action ref keeps its @ref suffix -- preserved quirk",
			value: "hashicorp/setup-terraform@v3",
			want:  "hashicorp/setup-terraform@v3",
		},
		{
			name:  "another two-segment action ref, same preserved quirk",
			value: "peter-evans/create-pull-request@v5",
			want:  "peter-evans/create-pull-request@v5",
		},
		{name: "actions/checkout is excluded", value: "actions/checkout@v4", want: ""},
		{name: "local action (./ prefix) is excluded", value: "./.github/actions/local-helper", want: ""},
		{name: "docker action is excluded", value: "docker://alpine:3.18", want: ""},
		{
			name:  "reusable-workflow-shaped value is excluded",
			value: "myorg/deployment-helm/.github/workflows/deploy.yaml@main",
			want:  "",
		},
		{
			name:  "subdirectory (composite) action ref -- @ref lives in the trailing segment, slug stays clean",
			value: "owner/repo/path/to/action@v1",
			want:  "owner/repo",
		},
		{name: "bare action ref with no @ref at all", value: "octo-org/octo-action", want: "octo-org/octo-action"},
		{name: "blank", value: "", want: ""},
		{name: "bare .github/ prefix is excluded", value: ".github/actions/local", want: ""},
		{
			name:  "subdirectory action pinned to a full SHA -- slug still clean",
			value: "owner/repo/action.yml@sha1234567890123456789012345678901234567890",
			want:  "owner/repo",
		},
		{name: "single segment, no owner/repo at all", value: "owner-only", want: ""},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := githubActionsActionRepoRef(tc.value); got != tc.want {
				t.Errorf("githubActionsActionRepoRef(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

// TestGithubActionsLocalReusableWorkflowPathMatchesPreConsolidationBehavior
// is issue #5526's differential proof for
// githubActionsLocalReusableWorkflowPath. Every want value was captured by
// running the pre-#5526 standalone implementation over this exact input
// table.
func TestGithubActionsLocalReusableWorkflowPathMatchesPreConsolidationBehavior(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		value string
		want  string
	}{
		{name: "conventional ./ prefix", value: "./.github/workflows/release.yaml", want: ".github/workflows/release.yaml"},
		{name: "no ./ prefix -- GitHub accepts this shape too", value: ".github/workflows/verify.yaml@main", want: ".github/workflows/verify.yaml"},
		{
			name:  "remote reusable workflow shape is excluded",
			value: "owner/repo/.github/workflows/x.yml@main",
			want:  "",
		},
		{name: "blank", value: "", want: ""},
		{name: "path not under .github/workflows/ is excluded", value: "./workflows/x.yml", want: ""},
		{name: "leading slash is stripped", value: "/.github/workflows/x.yml@main", want: ".github/workflows/x.yml"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := githubActionsLocalReusableWorkflowPath(tc.value); got != tc.want {
				t.Errorf("githubActionsLocalReusableWorkflowPath(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

// TestExtractTerraformRefPin covers the query-parameter extraction table for
// the #5441 edge property first_party_ref_version: a Terraform/Terragrunt
// module source pin (the `ref=` query parameter on a go-getter style source
// string) that was previously computed but never carried onto the graph edge.
func TestExtractTerraformRefPin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "no query string",
			raw:  "git::https://example.test/org/mod.git",
			want: "",
		},
		{
			name: "ref only",
			raw:  "git::https://example.test/org/mod.git?ref=v1.2.3",
			want: "v1.2.3",
		},
		{
			name: "ref among other query params",
			raw:  "git::https://example.test/org/mod.git?depth=1&ref=v1.2.3",
			want: "v1.2.3",
		},
		{
			name: "ref before other query params",
			raw:  "git::https://example.test/org/mod.git?ref=v1.2.3&depth=1",
			want: "v1.2.3",
		},
		{
			name: "empty ref value",
			raw:  "git::https://example.test/org/mod.git?ref=",
			want: "",
		},
		{
			name: "query string without ref",
			raw:  "git::https://example.test/org/mod.git?depth=1",
			want: "",
		},
		{
			name: "empty source",
			raw:  "",
			want: "",
		},
		{
			name: "whitespace only source",
			raw:  "   ",
			want: "",
		},
		{
			name: "registry source with ref-like version suffix is not a query ref",
			raw:  "terraform-aws-modules/vpc/aws",
			want: "",
		},
		{
			// P2 finding F7: a trailing URL fragment must not fold into the
			// ref value. A "#" always demarcates a fragment identifier,
			// separate from the query string it follows; "v1.2.3#subdir"
			// would be a corrupted pin, not a valid version.
			name: "ref followed by a trailing URL fragment",
			raw:  "git::https://example.test/org/mod.git?ref=v1.2.3#subdir",
			want: "v1.2.3",
		},
		{
			name: "ref followed by a fragment with other query params first",
			raw:  "git::https://example.test/org/mod.git?depth=1&ref=v1.2.3#readme",
			want: "v1.2.3",
		},
		{
			name: "empty ref value with a trailing fragment",
			raw:  "git::https://example.test/org/mod.git?ref=#subdir",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ExtractTerraformRefPin(tt.raw); got != tt.want {
				t.Fatalf("ExtractTerraformRefPin(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

// TestExtractTerraformRefPinDoesNotChangeNormalizeTerraformFirstPartyRef
// guards the explicit design constraint that the new pin-extraction helper
// must not alter normalizeTerraformFirstPartyRef's existing stripped-ref
// output, which has pinned consumers (module_name/source_ref matching).
func TestExtractTerraformRefPinDoesNotChangeNormalizeTerraformFirstPartyRef(t *testing.T) {
	t.Parallel()

	raw := "git::https://example.test/org/mod.git?ref=v1.2.3"
	wantNormalized := "https://example.test/org/mod.git"
	if got := normalizeTerraformFirstPartyRef(raw); got != wantNormalized {
		t.Fatalf("normalizeTerraformFirstPartyRef(%q) = %q, want %q (must stay unchanged)", raw, got, wantNormalized)
	}
	if got, want := ExtractTerraformRefPin(raw), "v1.2.3"; got != want {
		t.Fatalf("ExtractTerraformRefPin(%q) = %q, want %q", raw, got, want)
	}
}

// TestJenkinsCIPipelinesB7FixtureResolves guards the B-7 corpus fixture
// tests/fixtures/ecosystems/jenkins-ci-pipelines against drift. It reads the
// committed Jenkinsfile, runs the same discovery+resolution the pipeline runs,
// and asserts the explicit GitHub checkout URL resolves to the in-corpus
// deployable-source repository as a DISCOVERS_CONFIG_IN edge carrying
// JENKINS_GITHUB_REPOSITORY evidence. The golden-corpus gate asserts the same
// edge on the real graph backend, filtered by that evidence kind; this test is
// the fast, Docker-free proof that the fixture content produces the edge the
// gate requires.
func TestJenkinsCIPipelinesB7FixtureResolves(t *testing.T) {
	t.Parallel()

	jenkinsfilePath := filepath.Join("..", "..", "..", "tests", "fixtures", "ecosystems",
		"jenkins-ci-pipelines", "Jenkinsfile")
	content, err := os.ReadFile(jenkinsfilePath)
	if err != nil {
		t.Fatalf("read B-7 jenkins fixture: %v", err)
	}

	envelopes := []facts.Envelope{
		{
			ScopeID: "jenkins-ci-pipelines",
			Payload: map[string]any{
				"relative_path": "Jenkinsfile",
				"content":       string(content),
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var jenkinsEvidence *EvidenceFact
	for i := range evidence {
		if evidence[i].EvidenceKind == EvidenceKindJenkinsGitHubRepository &&
			evidence[i].TargetRepoID == "deployable-source" {
			jenkinsEvidence = &evidence[i]
			break
		}
	}
	if jenkinsEvidence == nil {
		t.Fatalf("fixture produced no JENKINS_GITHUB_REPOSITORY evidence resolving to deployable-source; got %+v", evidence)
	}
	if jenkinsEvidence.RelationshipType != RelDiscoversConfigIn {
		t.Fatalf("evidence relationship = %q, want %q", jenkinsEvidence.RelationshipType, RelDiscoversConfigIn)
	}

	_, resolved := Resolve(evidence, nil, 0)
	found := false
	for _, r := range resolved {
		if r.RelationshipType == RelDiscoversConfigIn &&
			r.SourceRepoID == "jenkins-ci-pipelines" &&
			r.TargetRepoID == "deployable-source" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fixture did not resolve a DISCOVERS_CONFIG_IN jenkins-ci-pipelines -> deployable-source; resolved=%+v", resolved)
	}
}

func TestAnsibleJenkinsFixtureEmitsControllerRepoEvidence(t *testing.T) {
	t.Parallel()

	jenkinsfilePath := ansibleJenkinsFixturePath(t, "Jenkinsfile")
	jenkinsfile := readAnsibleJenkinsFixture(t, "Jenkinsfile")
	parsedJenkinsfile := recorded.LoadFileFromSource(
		t,
		filepath.Join("testdata", "recorded", "ansible_jenkins_jenkinsfile.fixture.json"),
		jenkinsfilePath,
	).Payload
	evidence := DiscoverEvidence(
		[]facts.Envelope{
			{
				ScopeID: "controller-service",
				Payload: map[string]any{
					"artifact_type":    "groovy",
					"relative_path":    "Jenkinsfile",
					"content":          jenkinsfile,
					"parsed_file_data": parsedJenkinsfile,
				},
			},
			{
				ScopeID: "controller-service",
				Payload: map[string]any{
					"artifact_type": "ansible_playbook",
					"relative_path": "deploy.yml",
					"content":       readAnsibleJenkinsFixture(t, "deploy.yml"),
					"parsed_file_data": map[string]any{
						"ansible_role_references": []any{
							map[string]any{
								"reference_key": "roles",
								"role_name":     "website_import",
								"source_ref":    "git+https://github.com/myorg/portal-websites.git",
							},
						},
					},
				},
			},
		},
		[]CatalogEntry{
			{RepoID: "controller-pipelines", Aliases: []string{"controller-pipelines"}},
			{RepoID: "automation-configs", Aliases: []string{"automation-configs"}},
			{RepoID: "portal-websites", Aliases: []string{"portal-websites"}},
		},
	)

	assertFixtureEvidence(t, evidence, EvidenceKindJenkinsSharedLibrary, "controller-pipelines", RelDiscoversConfigIn)
	assertFixtureEvidence(t, evidence, EvidenceKindJenkinsGitHubRepository, "automation-configs", RelDiscoversConfigIn)
	assertFixtureEvidence(t, evidence, EvidenceKindAnsibleRoleReference, "portal-websites", RelDependsOn)
}

func assertFixtureEvidence(
	t *testing.T,
	evidence []EvidenceFact,
	kind EvidenceKind,
	targetRepoID string,
	relationshipType RelationshipType,
) {
	t.Helper()

	for _, fact := range evidence {
		if fact.EvidenceKind != kind {
			continue
		}
		if fact.TargetRepoID != targetRepoID {
			continue
		}
		if fact.RelationshipType != relationshipType {
			t.Fatalf(
				"%s relationship type = %q, want %q",
				kind, fact.RelationshipType, relationshipType,
			)
		}
		return
	}

	t.Fatalf("missing %s evidence targeting %q", kind, targetRepoID)
}

func ansibleJenkinsFixturePath(t *testing.T, parts ...string) string {
	t.Helper()
	allParts := append(
		[]string{"tests", "fixtures", "ecosystems", "ansible_jenkins_automation"},
		parts...,
	)
	return reporoot.Join(t, allParts...)
}

func readAnsibleJenkinsFixture(t *testing.T, parts ...string) string {
	t.Helper()

	path := ansibleJenkinsFixturePath(t, parts...)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) error = %v", path, err)
	}
	return string(body)
}
