// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"regexp"
	"testing"
)

func TestPublicTextStripsTrackerReferences(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"no reference is untouched", "Plain text (default 5, see docs).", "Plain text (default 5, see docs)."},
		{"bare parenthetical", "Lease TTL (#7047).", "Lease TTL."},
		{"keyword parenthetical", "Login config file (issue #5166, F-5).", "Login config file."},
		{"qualified references", "they retract (eshu-hq/eshu#12471, eshu-hq/eshu#12540).", "they retract."},
		{"delivery label", "the backstop loop (#11942 Stage 2B).", "the backstop loop."},
		{"label words before the rest", "the claim holds its row (#7638 item 2, arbiter-ruled 30m interim).", "the claim holds its row (30m interim)."},
		{"keeps the other parenthetical content", "default (64 MiB, #12490).", "default (64 MiB)."},
		{"keeps a repository name", "satellite (eshu-hq/eshu-collector-prometheus-mimir, #10619).", "satellite (eshu-hq/eshu-collector-prometheus-mimir)."},
		{"inline reference", "Run the #7635 producer-activation consumer.", "Run the producer-activation consumer."},
		{"since reference", "On by default since #11942 Stage 2B. Accepts 1.", "On by default. Accepts 1."},
		{"ruling label", "enrichment (Arbiter Ruling 4, eshu-hq/eshu#12858).", "enrichment."},
		{"alpha ruling label", "fails startup (ruling a9-143.1).", "fails startup."},
		{"pr and bin codes", "guarded by flag (PR-3c) until rollout passes (BIN1) in Wave 2.", "guarded by flag until rollout passes."},
		{"cutover shorthand", "enabled after S5 cutover.", "enabled."},
		{"evidence trailers", "Checks files. No-Regression Evidence: docs only. No-Observability-Change: none.", "Checks files."},
		{"loopback list stays intact", "origin (localhost, 127.0.0.1, ::1) (#4964).", "origin (localhost, 127.0.0.1, ::1)."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := publicText(tc.in); got != tc.want {
				t.Fatalf("publicText(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestRenderedReferenceCarriesNoTrackerReferences keeps the committed public
// reference free of raw issue numbers, internal review labels, and standalone
// delivery labels such as "Stage 2B", "PR3c", or "S1:". Entry
// descriptions may keep them for maintainers; the renderer must drop them.
func TestRenderedReferenceCarriesNoTrackerReferences(t *testing.T) {
	t.Parallel()
	banned := regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_&/-])(?:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#[0-9]{3,6}\b|\barbiter\b|\bruling\s+a[0-9]|\bNo-Regression\s+Evidence:|\bNo-Observability-Change:|\bBIN[0-9]+\b|\bB-(?:7|12)\b|\bIfá\b|\bPR-?[0-9][0-9a-z-]*\b|\bS[0-9]+(?::|\s+cutover)\b|\bStage\s+[0-9]|\bWave\s+[0-9]`)
	pages, err := Default().RenderPages()
	if err != nil {
		t.Fatalf("render reference pages: %v", err)
	}
	for _, page := range pages {
		if loc := banned.FindStringIndex(page.Content); loc != nil {
			start := max(loc[0]-40, 0)
			end := min(loc[1]+40, len(page.Content))
			t.Errorf("%s carries a tracker reference or internal label: %q", page.Path, page.Content[start:end])
		}
	}
}

// TestRenderedReferenceCarriesNoDanglingPlanningFragments catches a
// parenthetical that survives tracker stripping as a bare planning verb, such
// as "(wires the derive)" left behind by "(#8155 PR3b-2c-2 wires the derive)",
// and any parenthetical emptied down to nothing.
func TestRenderedReferenceCarriesNoDanglingPlanningFragments(t *testing.T) {
	t.Parallel()
	dangling := regexp.MustCompile(`(?i)\((?:wires|adds|lands|introduced|introduces|ships|follows)\b[^()]*\)|\(\s*[,;/]?\s*\)`)
	pages, err := Default().RenderPages()
	if err != nil {
		t.Fatalf("render reference pages: %v", err)
	}
	for _, page := range pages {
		for _, loc := range dangling.FindAllStringIndex(page.Content, -1) {
			start := max(loc[0]-40, 0)
			end := min(loc[1]+40, len(page.Content))
			t.Errorf("%s carries a dangling planning parenthetical: %q", page.Path, page.Content[start:end])
		}
	}
}

func TestAuthBootstrapEntriesCiteFlattenedCLICommands(t *testing.T) {
	t.Parallel()
	staleAdmin := regexp.MustCompile(`\beshu admin (?:initial-credential|reopen-setup)\b`)
	wants := map[string]*regexp.Regexp{
		"ESHU_AUTH_BOOTSTRAP_MODE":      regexp.MustCompile(`\beshu initial-credential\b.*eshu-admin`),
		"ESHU_AUTH_SETUP_REOPEN":        regexp.MustCompile(`\beshu reopen-setup --confirm\b.*eshu-admin`),
		"ESHU_WORKFLOW_CLAIM_PLANE_URL": regexp.MustCompile(`\beshu-admin status\b`),
	}
	for name, want := range wants {
		entry, ok := Default().Lookup(name)
		if !ok {
			t.Fatalf("missing env registry entry %q", name)
		}
		if !want.MatchString(entry.Description) {
			t.Errorf("%s description %q does not match %s", name, entry.Description, want)
		}
		if staleAdmin.MatchString(entry.Description) {
			t.Errorf("%s description %q still cites stuttering eshu admin prefix", name, entry.Description)
		}
	}
	claimPlane, _ := Default().Lookup("ESHU_WORKFLOW_CLAIM_PLANE_URL")
	if regexp.MustCompile(`(^|[^-])\badmin-status\b`).MatchString(claimPlane.Description) {
		t.Errorf("ESHU_WORKFLOW_CLAIM_PLANE_URL description still cites retired admin-status: %q", claimPlane.Description)
	}
}
