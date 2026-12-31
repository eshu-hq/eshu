// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
)

// cassetteDomainFamilyExemptions names the only cassette fact kinds that may
// leave facts.DomainFamilyForFactKind unresolved, keyed by repo-relative
// cassette path. These cassettes are replay-tier fixtures consumed in memory
// by go/tools/internal/replay/offlinetier and go/tools/internal/replay/schemacompat;
// they are never committed through collector.Service into fact_records, so
// no domain-family partition routing applies to them. The git.* kinds are
// the offline tier's legacy structural kinds and
// replay.unknown_legacy_kind is schemareplay's intentional pass-through
// fixture. Every exemption must be exercised by its cassette (the walk
// fails a stale exemption), and no other cassette may join this map without
// a consumer that bypasses fact_records.
var cassetteDomainFamilyExemptions = map[string]map[string]struct{}{
	"testdata/cassettes/replayschema/historical-schema-versions.json": {
		"replay.unknown_legacy_kind": {},
	},
	"testdata/cassettes/replayoffline/nested-directory-tree.json": {
		"git.repository": {},
		"git.directory":  {},
	},
	"testdata/cassettes/replaydelta/multi-generation-tombstone.json": {
		"git.repository":      {},
		"git.directory":       {},
		"git.file":            {},
		"git.gitlab_job":      {},
		"git.gitlab_pipeline": {},
	},
}

// cassetteDomainFamilyProblems returns one problem per fact whose kind does
// not resolve to a domain family and is not exempt for rel. It records every
// exemption it applies in exercised so the caller can fail stale exemptions.
func cassetteDomainFamilyProblems(
	rel string,
	file cassette.File,
	exercised map[string]map[string]struct{},
) []string {
	var problems []string
	exempt := cassetteDomainFamilyExemptions[rel]
	for _, scope := range file.Scopes {
		for _, fact := range scope.Facts {
			if _, err := facts.DomainFamilyForFactKind(fact.FactKind); err == nil {
				continue
			}
			if _, ok := exempt[fact.FactKind]; ok {
				if exercised[rel] == nil {
					exercised[rel] = make(map[string]struct{})
				}
				exercised[rel][fact.FactKind] = struct{}{}
				continue
			}
			problems = append(problems, scope.ScopeID+": "+fact.FactKind)
		}
	}
	return problems
}

// TestCassetteFactKindsResolveDomainFamily is the #13109 regression: every
// fact in every committed cassette must resolve through
// facts.DomainFamilyForFactKind before a cassette replay can commit its
// generation into fact_records. The golden-corpus gate failed at commit
// (not at capture or snapshot diff) because the vaultlive cassette carried
// secrets_iam.vault_auth_mount and the azurecloud cassette carried
// azure_resource, neither of which is a registered fact kind; both had been
// silently inert to reducer kind matching until #11944 made the
// fact_records writer fail closed on an unmapped kind. Walking every
// cassette here keeps any future kind drift failing in this package's tests
// instead of in the nightly live gate.
func TestCassetteFactKindsResolveDomainFamily(t *testing.T) {
	t.Parallel()

	paths, err := collectCassetteFiles("../../../../testdata/cassettes")
	if err != nil {
		t.Fatalf("walk cassettes: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no cassette files found under testdata/cassettes; walk root or working directory is wrong")
	}

	checked := 0
	exercised := make(map[string]map[string]struct{})
	regressed := map[string]int{
		"testdata/cassettes/authenticatesvaultrole/ifa-authenticates-vault-role-family.json": 0,
		"testdata/cassettes/cloudresource/ifa-cloud-resource-family.json":                    0,
		"testdata/cassettes/vulnerabilityintelligence/vuln-collector-nvd.json":               0,
	}
	for _, path := range paths {
		skip := false
		for _, suffix := range nonCassetteSuffixes {
			if strings.HasSuffix(path, suffix) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		file, err := cassette.ParseAndValidate(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		rel := manifestRelativeCassettePath(path)
		for _, problem := range cassetteDomainFamilyProblems(rel, file, exercised) {
			t.Errorf("%s: fact kind does not resolve a domain family: %s", rel, problem)
		}
		for _, scope := range file.Scopes {
			checked += len(scope.Facts)
			if _, ok := regressed[rel]; ok {
				regressed[rel] += len(scope.Facts)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no cassette facts checked; this check passed vacuously")
	}
	for rel, count := range regressed {
		if count == 0 {
			t.Fatalf("regressed cassette %s contributed no facts; the #13109 cases are not covered", rel)
		}
	}

	var stale []string
	for rel, kinds := range cassetteDomainFamilyExemptions {
		for kind := range kinds {
			if _, ok := exercised[rel][kind]; !ok {
				stale = append(stale, rel+": "+kind)
			}
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		t.Fatalf("stale domain-family exemptions (cassette no longer carries the kind): %v", stale)
	}
}

// TestCassetteDomainFamilyProblemsRejectsUnknownKind proves the guard
// reports an unmapped kind in a cassette that commits into fact_records,
// and applies an exemption only to the replay-tier cassette it names.
func TestCassetteDomainFamilyProblemsRejectsUnknownKind(t *testing.T) {
	t.Parallel()

	file := cassette.File{Scopes: []cassette.Scope{{
		ScopeID: "vault_live:cluster:demo",
		Facts:   []cassette.Fact{{FactKind: "secrets_iam.vault_auth_mount"}},
	}}}
	exercised := make(map[string]map[string]struct{})
	problems := cassetteDomainFamilyProblems(
		"testdata/cassettes/authenticatesvaultrole/ifa-authenticates-vault-role-family.json", file, exercised)
	if len(problems) != 1 {
		t.Fatalf("problems = %v, want the unmapped vault kind reported once", problems)
	}

	legacy := cassette.File{Scopes: []cassette.Scope{{
		ScopeID: "replay-schema-compat",
		Facts:   []cassette.Fact{{FactKind: "replay.unknown_legacy_kind"}},
	}}}
	problems = cassetteDomainFamilyProblems(
		"testdata/cassettes/replayschema/historical-schema-versions.json", legacy, exercised)
	if len(problems) != 0 {
		t.Fatalf("problems = %v, want the schemareplay fixture exempt", problems)
	}
	problems = cassetteDomainFamilyProblems(
		"testdata/cassettes/cloudresource/ifa-cloud-resource-family.json", legacy, exercised)
	if len(problems) != 1 {
		t.Fatalf("problems = %v, want the exemption scoped to its own cassette", problems)
	}
}
