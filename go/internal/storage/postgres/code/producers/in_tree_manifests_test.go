// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producerstore

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/parsercontract/pathrule"
)

func TestInTreePackageManifestsQueryShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"WITH manifest AS MATERIALIZED",
		"relative_path = 'package.json' OR relative_path LIKE '%/package.json'",
		"relative_path = 'pom.xml' OR relative_path LIKE '%/pom.xml'",
		"relative_path = 'composer.json' OR relative_path LIKE '%/composer.json'",
		"relative_path = 'pyproject.toml' OR relative_path LIKE '%/pyproject.toml'",
		"node_modules",
		"vendor/",
		pathrule.FixtureDirPattern,
		"tagged.tag_activated_at IS NOT NULL",
		"generation.status = 'active'",
	} {
		if !strings.Contains(InTreePackageManifestsQuery, want) {
			t.Fatalf("InTreePackageManifestsQuery missing %q", want)
		}
	}
}

func TestStoreListActiveManifestOwnerDeclarationsExtractsAllFourEcosystems(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{
		rows: [][3]any{
			{"repo-npm", "package.json", `{"name":"@Acme/Shared-SDK"}`},
			{"repo-maven", "pom.xml", `<project><parent><groupId>com.acme</groupId></parent><artifactId>core-lib</artifactId></project>`},
			{"repo-composer", "composer.json", `{"name":"Acme/PHP-SDK"}`},
			{"repo-pypi", "pyproject.toml", "[project]\nname = \"Acme_Core.Utils\"\n"},
			{"repo-poetry", "services/worker/pyproject.toml", "[tool.poetry]\nname = \"Acme.Worker\"\n"},
			{"repo-invalid", "package.json", `{"name": 123}`},
			{"repo-invalid-composer", "composer.json", `{"name": "not-valid"}`},
		},
	}

	got, err := New(queryer).ListActiveManifestOwnerDeclarations(context.Background())
	if err != nil {
		t.Fatalf("ListActiveManifestOwnerDeclarations() error = %v", err)
	}
	if len(queryer.queries) != 1 || queryer.queries[0] != InTreePackageManifestsQuery {
		t.Fatalf("unexpected queries: %v", queryer.queries)
	}
	want := []ManifestOwnerRow{
		{RepoID: "repo-npm", Ecosystem: "npm", PackageName: "@acme/shared-sdk", RelativePath: "package.json"},
		{RepoID: "repo-maven", Ecosystem: "maven", PackageName: "com.acme:core-lib", RelativePath: "pom.xml"},
		{RepoID: "repo-composer", Ecosystem: "composer", PackageName: "acme/php-sdk", RelativePath: "composer.json"},
		{RepoID: "repo-pypi", Ecosystem: "pypi", PackageName: "acme-core-utils", RelativePath: "pyproject.toml"},
		{RepoID: "repo-poetry", Ecosystem: "pypi", PackageName: "acme-worker", RelativePath: "services/worker/pyproject.toml"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d rows (%#v), want %d (%#v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
