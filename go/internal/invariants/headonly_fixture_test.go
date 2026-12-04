// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"strings"
	"testing"
)

func TestExceptionPairs(t *testing.T) {
	t.Parallel()
	repo := fixtureTree(t)
	grants, err := parseExceptions("# header\n" +
		"k\tgo/a\tgo/b\tprod\tbirth\tabc:go/a/a.go\t-\n" +
		"k\tgo/a\tgo/c\txtest\tlater\tabc:go/a/a_test.go\t-\n" +
		"k\tgo/b\tgo/d\ttest\tlater\tabc:go/b/b_test.go\t-\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, subject, target string
		excused               int
		want                  string
	}{
		{name: "excepted production pair", subject: "go/a", target: "go/b", excused: 1},
		{name: "other pair stays banned", subject: "go/a", target: "go/b|go/d", want: "tagged.go:5"},
		{name: "external test pair", subject: "go/a", target: "go/c (tests)", excused: 1},
		{name: "same-package test pair", subject: "go/b", target: "go/d (testonly)", excused: 1},
		{name: "another importer", subject: "go/c", target: "any", want: "std:net/http"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			targets := strings.Split(tt.target, "|")
			var found []string
			excused := 0
			for _, target := range targets {
				got, used := repo.violations(ban{id: "k", subject: tt.subject, target: target, excepted: grants["k"]})
				found = append(found, got...)
				excused += len(used)
			}
			if len(targets) == 1 && excused != tt.excused {
				t.Fatalf("excused %d pairs, want %d (%v)", excused, tt.excused, found)
			}
			expect(t, found, nil, tt.want)
		})
	}
	wrongScope := map[hit]bool{{importer: "go/a", imported: "go/c", scope: "test"}: true}
	found, _ := repo.violations(ban{id: "k", subject: "go/a", target: "go/c (tests)", excepted: wrongScope})
	expect(t, found, nil, "a_test.go:3")
	if _, err := parseExceptions("k\tshort\n"); err == nil {
		t.Fatal("a short exception row parsed without error")
	}
}

func TestStaleCitations(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{"go/a/README.md": "intro\n\nLabels stay bounded.\n"})
	cite := []citation{{id: "k", path: "go/a/README.md", phrase: "stay bounded"}}
	expect(t, staleCitations(root, cite), nil, "")
	cite[0].phrase = "stay unbounded"
	expect(t, staleCitations(root, cite), nil, "no longer holds")
	cite[0].path = "go/a/GONE.md"
	expect(t, staleCitations(root, cite), nil, "no longer holds")
}

func TestRevivedGoneRows(t *testing.T) {
	t.Parallel()
	repo := fixtureTree(t)
	gone := []ban{{id: "a", subject: "go/zz", target: "go/b"}, {id: "b", subject: "go/a", target: "go/zz (tests)"}}
	expect(t, repo.revived(gone), nil, "")
	expect(t, repo.revived([]ban{{id: "c", subject: "go/a", target: "go/b"}}), nil, "is no longer gone")
}

func TestCitedDepguardRules(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{
		"go/go.mod":      "module example.test/go\n",
		"go/q/x.go":      "package q\n\nimport _ \"example.org/driver/v5\"\n",
		"go/q/y.go":      "package q\n",
		"go/q/z_test.go": "package q\n\nimport _ \"example.org/driver/v5\"\n",
	})
	repo, err := loadRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	config := func(exempt string) []byte {
		return []byte("linters:\n  settings:\n    depguard:\n      rules:\n        no-driver:\n" +
			"          files:\n            - \"**/q/**\"\n            - \"!**/q/*_test.go\"\n" + exempt +
			"          deny:\n            - pkg: example.org/driver\n")
	}
	exemptX := "            - \"!**/q/x.go\"\n"
	cited := citedRule{id: "k", rule: "no-driver", subject: "go/q", target: "ext:example.org/driver", fileScoped: true, exempt: []string{"x.go"}}
	for _, tt := range []struct {
		name   string
		config []byte
		rule   citedRule
		want   string
	}{
		{name: "intact", config: config(exemptX), rule: cited},
		{name: "rule removed", config: []byte("linters: {}\n"), rule: cited, want: "no depguard rule"},
		{name: "exemption removed", config: config(""), rule: cited, want: "exempts []"},
		{name: "exemption added", config: config(exemptX + "            - \"!**/q/y.go\"\n"), rule: cited, want: "exempts [x.go y.go]"},
		{name: "target no longer denied", config: config(exemptX), rule: citedRule{id: "k", rule: "no-driver", subject: "go/q", target: "ext:example.org/other"}, want: "does not deny"},
		{name: "whole-package row", config: config(""), rule: citedRule{id: "k", rule: "no-driver", subject: "go/q", target: "ext:example.org/driver"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := repo.depguardProblems(tt.config, []citedRule{tt.rule})
			expect(t, got, err, tt.want)
		})
	}
}

func TestMainsReaching(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{
		"go/go.mod":           "module example.test/go\n",
		"go/proof/p.go":       "package proof\n",
		"go/mid/m.go":         "package mid\n\nimport _ \"example.test/go/proof\"\n",
		"go/cmd/bad/main.go":  "package main\n\nimport _ \"example.test/go/mid\"\n",
		"go/cmd/ok/main.go":   "package main\n",
		"go/cmd/ok/m_test.go": "package main\n\nimport _ \"example.test/go/proof\"\n",
	})
	repo, err := loadRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	got, mains := repo.mainsReaching("go/proof")
	if mains != 2 || len(got) != 1 || !strings.Contains(got[0], "go/cmd/bad") {
		t.Fatalf("mainsReaching = %v of %d mains", got, mains)
	}
}
