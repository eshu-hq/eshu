// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package manifestdep_test

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/manifestdep"
)

func TestOwnerIndexEmptyUniqueAndAmbiguousState(t *testing.T) {
	t.Parallel()

	empty := manifestdep.BuildOwnerIndex(nil)
	if !empty.Empty() {
		t.Error("BuildOwnerIndex(nil).Empty() = false, want true")
	}
	if got := empty.UniqueOwners(); got != nil {
		t.Errorf("empty.UniqueOwners() = %+v, want nil", got)
	}
	if got := empty.AmbiguousKeys(); got != nil {
		t.Errorf("empty.AmbiguousKeys() = %+v, want nil", got)
	}

	// Unique-only index must report Empty() == false and AmbiguousKeys() == nil.
	uniqueOnly := manifestdep.BuildOwnerIndex([]manifestdep.OwnerDeclaration{
		{RepoID: "repo-npm", Ecosystem: "npm", PackageName: "@acme/sdk", RelativePath: "package.json"},
	})
	if uniqueOnly.Empty() {
		t.Error("uniqueOnly.Empty() = true, want false")
	}
	if got := uniqueOnly.AmbiguousKeys(); got != nil {
		t.Errorf("uniqueOnly.AmbiguousKeys() = %+v, want nil", got)
	}

	// Ambiguous-only index must report Empty() == false and UniqueOwners() == nil.
	ambiguousOnly := manifestdep.BuildOwnerIndex([]manifestdep.OwnerDeclaration{
		{RepoID: "repo-a", Ecosystem: "npm", PackageName: "@acme/dup", RelativePath: "package.json"},
		{RepoID: "repo-b", Ecosystem: "npm", PackageName: "@acme/dup", RelativePath: "package.json"},
		{RepoID: "repo-c", Ecosystem: "npm", PackageName: "@acme/dup", RelativePath: "package.json"},
	})
	if ambiguousOnly.Empty() {
		t.Error("ambiguousOnly.Empty() = true, want false")
	}
	if got := ambiguousOnly.UniqueOwners(); got != nil {
		t.Errorf("ambiguousOnly.UniqueOwners() = %+v, want nil", got)
	}
	wantAmb := []manifestdep.OwnerKey{{Ecosystem: manifestdep.EcosystemNPM, PackageName: "@acme/dup"}}
	if got := ambiguousOnly.AmbiguousKeys(); !reflect.DeepEqual(got, wantAmb) {
		t.Errorf("ambiguousOnly.AmbiguousKeys() = %+v, want %+v", got, wantAmb)
	}
}

func TestOwnerIndexDeterministicOrderingAndFiltering(t *testing.T) {
	t.Parallel()

	// Intentionally order package names inversely to ecosystem names so any
	// broken ecosystem-vs-name sort comparison swaps entries.
	idx := manifestdep.BuildOwnerIndex([]manifestdep.OwnerDeclaration{
		// Ignored invalid/excluded declarations.
		{RepoID: "   ", Ecosystem: "npm", PackageName: "@acme/blank-repo", RelativePath: "package.json"},
		{RepoID: "repo-excluded", Ecosystem: "npm", PackageName: "@acme/vendored", RelativePath: "node_modules/@acme/vendored/package.json"},
		{RepoID: "repo-unknown-eco", Ecosystem: "cargo", PackageName: "serde", RelativePath: "Cargo.toml"},
		{RepoID: "repo-bad-name", Ecosystem: "maven", PackageName: "missing-colon", RelativePath: "pom.xml"},

		// Unique owners across ecosystems and within the same ecosystem.
		{RepoID: "repo-py", Ecosystem: "python", PackageName: "Alpha_Py", RelativePath: "pyproject.toml"},
		{RepoID: "repo-npm-b", Ecosystem: "NPM", PackageName: "beta-pkg", RelativePath: "package.json"},
		{RepoID: "repo-npm-a", Ecosystem: "npm", PackageName: "alpha-pkg", RelativePath: "package.json"},
		{RepoID: "repo-npm-a", Ecosystem: "npm", PackageName: "ALPHA-PKG", RelativePath: "packages/sub/package.json"},
		{RepoID: "repo-composer", Ecosystem: "composer", PackageName: "acme/zeta-php", RelativePath: "composer.json"},
		{RepoID: "repo-maven", Ecosystem: "maven", PackageName: "com.acme:mid-lib", RelativePath: "pom.xml"},

		// Ambiguous owners across ecosystems and within the same ecosystem.
		{RepoID: "repo-amb-1", Ecosystem: "pypi", PackageName: "dup_alpha", RelativePath: "pyproject.toml"},
		{RepoID: "repo-amb-2", Ecosystem: "pip", PackageName: "dup-alpha", RelativePath: "pyproject.toml"},
		{RepoID: "repo-amb-1", Ecosystem: "npm", PackageName: "dup-b", RelativePath: "package.json"},
		{RepoID: "repo-amb-2", Ecosystem: "npm", PackageName: "dup-b", RelativePath: "package.json"},
		{RepoID: "repo-amb-1", Ecosystem: "npm", PackageName: "dup-a", RelativePath: "package.json"},
		{RepoID: "repo-amb-2", Ecosystem: "npm", PackageName: "dup-a", RelativePath: "package.json"},
		{RepoID: "repo-amb-1", Ecosystem: "composer", PackageName: "acme/z-dup", RelativePath: "composer.json"},
		{RepoID: "repo-amb-2", Ecosystem: "composer", PackageName: "acme/z-dup", RelativePath: "composer.json"},
	})

	if idx.Empty() {
		t.Fatal("idx.Empty() = true, want false")
	}

	wantUnique := []manifestdep.OwnerEntry{
		{Ecosystem: manifestdep.EcosystemComposer, PackageName: "acme/zeta-php", RepoID: "repo-composer"},
		{Ecosystem: manifestdep.EcosystemMaven, PackageName: "com.acme:mid-lib", RepoID: "repo-maven"},
		{Ecosystem: manifestdep.EcosystemNPM, PackageName: "alpha-pkg", RepoID: "repo-npm-a"},
		{Ecosystem: manifestdep.EcosystemNPM, PackageName: "beta-pkg", RepoID: "repo-npm-b"},
		{Ecosystem: manifestdep.EcosystemPyPI, PackageName: "alpha-py", RepoID: "repo-py"},
	}
	if got := idx.UniqueOwners(); !reflect.DeepEqual(got, wantUnique) {
		t.Errorf("UniqueOwners() =\n  %+v\nwant\n  %+v", got, wantUnique)
	}

	wantAmbiguous := []manifestdep.OwnerKey{
		{Ecosystem: manifestdep.EcosystemComposer, PackageName: "acme/z-dup"},
		{Ecosystem: manifestdep.EcosystemNPM, PackageName: "dup-a"},
		{Ecosystem: manifestdep.EcosystemNPM, PackageName: "dup-b"},
		{Ecosystem: manifestdep.EcosystemPyPI, PackageName: "dup-alpha"},
	}
	if got := idx.AmbiguousKeys(); !reflect.DeepEqual(got, wantAmbiguous) {
		t.Errorf("AmbiguousKeys() =\n  %+v\nwant\n  %+v", got, wantAmbiguous)
	}

	// Lookup checks across valid, ambiguous, missing, and invalid inputs.
	if repo, status := idx.Lookup("npm", "ALPHA-PKG"); status != manifestdep.LookupResolved || repo != "repo-npm-a" {
		t.Errorf("Lookup(npm, ALPHA-PKG) = (%q, %v), want (repo-npm-a, LookupResolved)", repo, status)
	}
	if repo, status := idx.Lookup("pip", "Dup.Alpha"); status != manifestdep.LookupAmbiguous || repo != "" {
		t.Errorf("Lookup(pip, Dup.Alpha) = (%q, %v), want (\"\", LookupAmbiguous)", repo, status)
	}
	if repo, status := idx.Lookup("npm", "nonexistent"); status != manifestdep.LookupNoOwner || repo != "" {
		t.Errorf("Lookup(npm, nonexistent) = (%q, %v), want (\"\", LookupNoOwner)", repo, status)
	}
	if repo, status := idx.Lookup("cargo", "serde"); status != manifestdep.LookupNoOwner || repo != "" {
		t.Errorf("Lookup(cargo, serde) = (%q, %v), want (\"\", LookupNoOwner)", repo, status)
	}
	if repo, status := idx.Lookup("maven", "invalid-no-colon"); status != manifestdep.LookupNoOwner || repo != "" {
		t.Errorf("Lookup(maven, invalid) = (%q, %v), want (\"\", LookupNoOwner)", repo, status)
	}
}

func TestNormalizeEcosystem(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
	}{
		{"npm", manifestdep.EcosystemNPM},
		{" NPM ", manifestdep.EcosystemNPM},
		{"maven", manifestdep.EcosystemMaven},
		{"composer", manifestdep.EcosystemComposer},
		{"pypi", manifestdep.EcosystemPyPI},
		{"pip", manifestdep.EcosystemPyPI},
		{"Python", manifestdep.EcosystemPyPI},
		{"cargo", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := manifestdep.NormalizeEcosystem(tc.raw); got != tc.want {
			t.Errorf("NormalizeEcosystem(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestNormalizePackageName(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		ecosystem string
		raw       string
		want      string
		wantOK    bool
	}{
		{"empty name rejected", "npm", "", "", false},
		{"whitespace name rejected", "npm", "   \t ", "", false},
		{"npm scoped lowercased", "npm", " @Acme/Shared-SDK ", "@acme/shared-sdk", true},
		{"maven valid trimmed and lowercased", "maven", " Com.Acme : Core-Lib ", "com.acme:core-lib", true},
		{"maven missing colon rejected", "maven", "com.acme.core-lib", "", false},
		{"maven empty groupId rejected", "maven", ":core-lib", "", false},
		{"maven blank groupId rejected", "maven", "   :core-lib", "", false},
		{"maven empty artifactId rejected", "maven", "com.acme:", "", false},
		{"maven blank artifactId rejected", "maven", "com.acme:   ", "", false},
		{"maven extra colon in artifactId rejected", "maven", "com.acme:core-lib:1.0.0", "", false},
		{"maven placeholder in groupId only rejected", "maven", "${project.groupId}:core-lib", "", false},
		{"maven placeholder in artifactId only rejected", "maven", "com.acme:${project.artifactId}", "", false},
		{"composer valid normalized", "composer", "Acme/PHP-SDK", "acme/php-sdk", true},
		{"composer platform token rejected", "composer", "php", "", false},
		{"composer missing package segment rejected", "composer", "acme/", "", false},
		{"pypi PEP 503 normalized", "pypi", "Acme_Core.Utils", "acme-core-utils", true},
		{"pip alias normalized", "pip", "My--Pkg__Name", "my-pkg-name", true},
		{"unknown ecosystem rejected", "cargo", "serde", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := manifestdep.NormalizePackageName(tc.ecosystem, tc.raw)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("NormalizePackageName(%q, %q) = (%q, %v), want (%q, %v)",
					tc.ecosystem, tc.raw, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestIsExcludedManifestPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		path string
		want bool
	}{
		{"", false},
		{"   ", false},
		{"package.json", false},
		{"services/api/pom.xml", false},
		{"packages/sdk/pyproject.toml", false},
		{"tests/fixtures/package.json", true},
		{"FIXTURES/package.json", true},
		{"testdata/pom.xml", true},
		{"examples/demo/composer.json", true},
		{"node_modules/react/package.json", true},
		{"sub/node_modules_cache/pkg/package.json", true},
		{"vendor/acme/pkg/composer.json", true},
		{`sub\Vendor\acme\composer.json`, true},
	}

	for _, tc := range cases {
		if got := manifestdep.IsExcludedManifestPath(tc.path); got != tc.want {
			t.Errorf("IsExcludedManifestPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
