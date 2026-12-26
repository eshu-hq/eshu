// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/testutil/recorded"
)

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

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}

	allParts := append(
		[]string{filepath.Dir(file), "..", "..", "..", "tests", "fixtures", "ecosystems", "ansible_jenkins_automation"},
		parts...,
	)
	return filepath.Join(allParts...)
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
