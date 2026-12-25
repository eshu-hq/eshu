// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import "testing"

func TestGolangciExclusionHygieneSeeded(t *testing.T) {
	t.Parallel()
	tree := writeTree(t, map[string]string{
		"go/internal/live/a.go":      "package live\n",
		"go/internal/live/a_test.go": "package live\n",
	})
	tests := []struct {
		name     string
		config   string
		maxRules int
		want     string
	}{
		{
			name: "clean live rules within ceiling",
			config: `linters:
  exclusions:
    rules:
      - path: _test\.go
      - path: 'internal/live/a\.go'
`,
			maxRules: 2,
		},
		{
			name: "dead path exclusion fails",
			config: `linters:
  exclusions:
    rules:
      - path: 'internal/gone/deleted\.go'
`,
			maxRules: 5,
			want:     `matches no .go file under go/`,
		},
		{
			name: "exceeding ratchet ceiling fails",
			config: `linters:
  exclusions:
    rules:
      - path: _test\.go
      - path: 'internal/live/a\.go'
`,
			maxRules: 1,
			want:     `exceeds ratchet ceiling 1`,
		},
		{
			name: "invalid regex fails",
			config: `linters:
  exclusions:
    rules:
      - path: '[unclosed'
`,
			maxRules: 5,
			want:     `invalid path regex`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := golangciExclusionProblems(tree, []byte(tt.config), tt.maxRules)
			expect(t, got, err, tt.want)
		})
	}
}

func TestNolintRatchetSeeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		files    map[string]string
		maxCount int
		want     string
	}{
		{
			name: "clean within ceiling ignores string literals and prose comments",
			files: map[string]string{
				"go/internal/p/a.go":          "package p\n\n// Prose mentions //nolint:errcheck without being a directive.\nvar s = `//nolint:errcheck`\nvar x = 1 //nolint:unused // seeded\n",
				"go/internal/p/testdata/b.go": "package p\nvar y = 2 //nolint:unused // ignored in testdata\n",
			},
			maxCount: 1,
		},
		{
			name: "added nolint over ceiling fails",
			files: map[string]string{
				"go/internal/p/a.go": "package p\nvar x = 1 //nolint:unused // first\nvar y = 2 //nolint:unused // second\n",
			},
			maxCount: 1,
			want:     "go/ has 2 real //nolint directives, exceeds ratchet ceiling 1",
		},
		{
			name: "nosec trailing nolint counts toward ceiling",
			files: map[string]string{
				"go/internal/p/a.go": "package p\nvar x = 1 // #nosec G304 -- ok //nolint:gosec // ok\n",
			},
			maxCount: 0,
			want:     "go/ has 1 real //nolint directives, exceeds ratchet ceiling 0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, got, err := nolintRatchetProblems(writeTree(t, tt.files), tt.maxCount)
			expect(t, got, err, tt.want)
		})
	}
}

func TestGolangciGocriticHygieneSeeded(t *testing.T) {
	t.Parallel()
	tree := writeTree(t, map[string]string{
		"go/internal/telemetry/instruments.go": "package telemetry\n",
		"go/internal/legacy/loop.go":           "package legacy\n",
		"go/internal/legacy/weak.go":           "package legacy\n",
		"go/internal/other/clean.go":           "package other\n",
	})
	baseConfig := `linters:
  enable:
    - gocritic
  settings:
    gocritic:
      disabled-checks:
        - hugeParam
  exclusions:
    rules:
      - path: go/internal/telemetry/instruments\.go
        linters:
          - gocritic
      - path: '(?:^|/)internal/legacy/loop\.go$'
        text: '^deferInLoop:'
        linters:
          - gocritic
      - path: '(?:^|/)internal/legacy/weak\.go$'
        text: '^weakCond:'
        linters:
          - gocritic
`
	tests := []struct {
		name               string
		config             string
		wholeFileAllowed   []string
		deferInLoopAllowed []string
		weakCondAllowed    []string
		ceilings           *gocriticHygieneCeilings
		want               string
	}{
		{
			name:               "clean enabled checks and tight legacy allowlists pass",
			config:             baseConfig,
			deferInLoopAllowed: []string{"go/internal/legacy/loop.go"},
			weakCondAllowed:    []string{"go/internal/legacy/weak.go"},
			ceilings:           &gocriticHygieneCeilings{wholeFile: 1, deferInLoop: 1, weakCond: 1},
		},
		{
			name: "re-disabling weakCond fails",
			config: `linters:
  enable:
    - gocritic
  settings:
    gocritic:
      disabled-checks:
        - weakCond
`,
			want: `must not re-disable weakCond`,
		},
		{
			name: "re-disabling deferInLoop fails",
			config: `linters:
  enable:
    - gocritic
  settings:
    gocritic:
      disabled-checks:
        - deferInLoop
`,
			want: `must not re-disable deferInLoop`,
		},
		{
			name: "re-disabling exitAfterDefer fails",
			config: `linters:
  enable:
    - gocritic
  settings:
    gocritic:
      disabled-checks:
        - exitAfterDefer
`,
			want: `must not re-disable exitAfterDefer`,
		},
		{
			name: "exitAfterDefer exclusion fails",
			config: `linters:
  enable:
    - gocritic
  exclusions:
    rules:
      - path: 'internal/other/clean\.go$'
        text: '^exitAfterDefer:'
        linters:
          - gocritic
`,
			want: `unexpected gocritic text exclusion "^exitAfterDefer:"`,
		},
		{
			name: "unlisted weakCond exclusion fails",
			config: `linters:
  enable:
    - gocritic
  exclusions:
    rules:
      - path: '(?:^|/)(?:internal/legacy/weak\.go|internal/other/clean\.go)$'
        text: '^weakCond:'
        linters:
          - gocritic
`,
			weakCondAllowed: []string{"go/internal/legacy/weak.go"},
			want:            `excludes go/internal/other/clean.go outside shrink-only allowlist`,
		},
		{
			name: "dead alternation branch fails",
			config: `linters:
  enable:
    - gocritic
  exclusions:
    rules:
      - path: '(?:^|/)(?:internal/legacy/weak\.go|internal/gone/deleted\.go)$'
        text: '^weakCond:'
        linters:
          - gocritic
`,
			weakCondAllowed: []string{"go/internal/legacy/weak.go"},
			want:            `branch "internal/gone/deleted\\.go" matches no .go file under go/`,
		},
		{
			name:               "stale allowlist entry after fixing file fails",
			config:             baseConfig,
			deferInLoopAllowed: []string{"go/internal/legacy/loop.go", "go/internal/other/clean.go"},
			weakCondAllowed:    []string{"go/internal/legacy/weak.go"},
			want:               `no longer excludes it; shrink allowlist`,
		},
		{
			name: "growing deferInLoop allowlist past ceiling fails",
			config: `linters:
  enable:
    - gocritic
  exclusions:
    rules:
      - path: go/internal/telemetry/instruments\.go
        linters:
          - gocritic
      - path: '(?:^|/)(?:internal/legacy/loop\.go|internal/other/clean\.go)$'
        text: '^deferInLoop:'
        linters:
          - gocritic
      - path: '(?:^|/)internal/legacy/weak\.go$'
        text: '^weakCond:'
        linters:
          - gocritic
`,
			deferInLoopAllowed: []string{"go/internal/legacy/loop.go", "go/internal/other/clean.go"},
			weakCondAllowed:    []string{"go/internal/legacy/weak.go"},
			ceilings:           &gocriticHygieneCeilings{wholeFile: 1, deferInLoop: 1, weakCond: 1},
			want:               `allowedDeferInLoopFiles has 2 files, exceeds ratchet ceiling 1`,
		},
		{
			name: "growing weakCond allowlist past ceiling fails",
			config: `linters:
  enable:
    - gocritic
  exclusions:
    rules:
      - path: go/internal/telemetry/instruments\.go
        linters:
          - gocritic
      - path: '(?:^|/)internal/legacy/loop\.go$'
        text: '^deferInLoop:'
        linters:
          - gocritic
      - path: '(?:^|/)(?:internal/legacy/weak\.go|internal/other/clean\.go)$'
        text: '^weakCond:'
        linters:
          - gocritic
`,
			deferInLoopAllowed: []string{"go/internal/legacy/loop.go"},
			weakCondAllowed:    []string{"go/internal/legacy/weak.go", "go/internal/other/clean.go"},
			ceilings:           &gocriticHygieneCeilings{wholeFile: 1, deferInLoop: 1, weakCond: 1},
			want:               `allowedWeakCondFiles has 2 files, exceeds ratchet ceiling 1`,
		},
		{
			name: "growing whole-file gocritic allowlist past ceiling fails",
			config: `linters:
  enable:
    - gocritic
  exclusions:
    rules:
      - path: go/internal/telemetry/instruments\.go
        linters:
          - gocritic
      - path: go/internal/other/clean\.go
        linters:
          - gocritic
      - path: '(?:^|/)internal/legacy/loop\.go$'
        text: '^deferInLoop:'
        linters:
          - gocritic
      - path: '(?:^|/)internal/legacy/weak\.go$'
        text: '^weakCond:'
        linters:
          - gocritic
`,
			wholeFileAllowed:   []string{"go/internal/telemetry/instruments.go", "go/internal/other/clean.go"},
			deferInLoopAllowed: []string{"go/internal/legacy/loop.go"},
			weakCondAllowed:    []string{"go/internal/legacy/weak.go"},
			ceilings:           &gocriticHygieneCeilings{wholeFile: 1, deferInLoop: 1, weakCond: 1},
			want:               `allowedGocriticWholeFileExclusions has 2 files, exceeds ratchet ceiling 1`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			wholeFileAllowed := tt.wholeFileAllowed
			if wholeFileAllowed == nil {
				wholeFileAllowed = []string{"go/internal/telemetry/instruments.go"}
			}
			ceilings := gocriticHygieneCeilings{
				wholeFile:   len(wholeFileAllowed),
				deferInLoop: len(tt.deferInLoopAllowed),
				weakCond:    len(tt.weakCondAllowed),
			}
			if tt.ceilings != nil {
				ceilings = *tt.ceilings
			}
			got, err := gocriticHygieneProblems(
				tree,
				[]byte(tt.config),
				requiredGocriticEnabledChecks,
				wholeFileAllowed,
				tt.deferInLoopAllowed,
				tt.weakCondAllowed,
				ceilings,
			)
			expect(t, got, err, tt.want)
		})
	}
}
