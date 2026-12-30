// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main is a golangci-lint Go plugin (loaded as a .so via
// linters.settings.custom.path) carrying Eshu's project-specific
// analyzers: eshuclock, eshunolint, and eshuexhaustive. It is a
// companion to tools/golangci-lint-filelength (the 800-line Go cap),
// kept as a separate plugin so the cap plugin's parity contract with
// scripts/dev/precommit-go.sh filecap stays untouched (#12384).
package main

import (
	"fmt"

	"golang.org/x/tools/go/analysis"
)

// analyzers is every analyzer this plugin can serve, keyed by name.
var analyzers = map[string]*analysis.Analyzer{
	ClockAnalyzer.Name:      ClockAnalyzer,
	NolintAnalyzer.Name:     NolintAnalyzer,
	ExhaustiveAnalyzer.Name: ExhaustiveAnalyzer,
}

// New is the constructor invoked by golangci-lint. A settings map
// carrying an "analyzer" key selects exactly one analyzer, so each
// custom linter entry in go/.golangci.yml gets its own diagnostics
// label from this one .so; without it, all analyzers are returned.
// An unknown name fails closed with an error: silently returning
// every analyzer would mislabel diagnostics under the wrong
// linter and could mask a typo'd config for months.
func New(settings any) ([]*analysis.Analyzer, error) {
	if name := selectedAnalyzer(settings); name != "" {
		a, ok := analyzers[name]
		if !ok {
			return nil, fmt.Errorf("eshu plugin: unknown analyzer %q (want one of eshuclock, eshunolint, eshuexhaustive)", name)
		}
		return []*analysis.Analyzer{a}, nil
	}
	return []*analysis.Analyzer{ClockAnalyzer, NolintAnalyzer, ExhaustiveAnalyzer}, nil
}

func selectedAnalyzer(settings any) string {
	m, ok := settings.(map[string]any)
	if !ok {
		return ""
	}
	name, _ := m["analyzer"].(string)
	return name
}
