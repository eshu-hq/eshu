// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployment

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var factRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+(?:AS\s+)?([a-z_][a-z0-9_]*))?\b`)

func assertOneToOneDomainFamilyPruning(t *testing.T, name, query string, expected []struct {
	qualifier string
	kinds     []string
},
) {
	t.Helper()
	matches := factRecordsScanRE.FindAllStringSubmatchIndex(query, -1)
	if len(matches) != len(expected) {
		t.Fatalf("%s: fact_records scan count = %d, want %d\n%s", name, len(matches), len(expected), query)
	}
	for i, loc := range matches {
		want := expected[i]
		if len(want.kinds) == 0 {
			t.Fatalf("%s scan[%d]: empty expected kinds", name, i)
		}
		var family string
		for _, kind := range want.kinds {
			got, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Fatalf("%s scan[%d]: DomainFamilyForFactKind(%q): %v", name, i, kind, err)
			}
			if family == "" {
				family = got
			} else if got != family {
				t.Fatalf("%s scan[%d]: kind %q maps to %q, expected single family %q", name, i, kind, got, family)
			}
		}

		gotQualifier := "fact_records"
		if loc[2] >= 0 && loc[3] >= 0 {
			cand := query[loc[2]:loc[3]]
			switch strings.ToUpper(cand) {
			case "JOIN", "LEFT", "RIGHT", "INNER", "OUTER", "CROSS", "WHERE", "ON", "ORDER", "GROUP", "LIMIT", "UNION":
			default:
				gotQualifier = cand
			}
		}
		if gotQualifier != want.qualifier {
			t.Errorf("%s scan[%d]: qualifier = %q, want %q", name, i, gotQualifier, want.qualifier)
		}

		windowEnd := len(query)
		if i+1 < len(matches) {
			windowEnd = matches[i+1][0]
		}
		window := query[loc[0]:windowEnd]
		predicate := want.qualifier + ".domain_family = '" + family + "'"
		if count := strings.Count(window, predicate); count != 1 {
			t.Errorf("%s scan[%d]: predicate %q count in bounded window = %d, want 1\nwindow:\n%s", name, i, predicate, count, window)
		}
	}
}

// TestDeploymentDomainFamilyPruningMatchesFactKind is the #12920/#11944
// fail-closed 1:1 scan-to-predicate drift guard for ecs_task_store.go and
// live_evidence_store.go.
func TestDeploymentDomainFamilyPruningMatchesFactKind(t *testing.T) {
	t.Parallel()

	type scanExpect = struct {
		qualifier string
		kinds     []string
	}
	cases := []struct {
		name     string
		query    string
		expected []scanExpect
	}{
		{
			name:  "ecsTaskReadAllScopesSQL",
			query: ecsTaskReadAllScopesSQL,
			expected: []scanExpect{
				{qualifier: "service", kinds: []string{"aws_resource"}},
				{qualifier: "task", kinds: []string{"aws_resource"}},
			},
		},
		{
			name:  "ecsTaskReadScopedSQL",
			query: ecsTaskReadScopedSQL,
			expected: []scanExpect{
				{qualifier: "service", kinds: []string{"aws_resource"}},
				{qualifier: "task", kinds: []string{"aws_resource"}},
			},
		},
		{
			name:  "ecsImageRefsReadSQL",
			query: ecsImageRefsReadSQL,
			expected: []scanExpect{
				{qualifier: "ref", kinds: []string{"aws_image_reference"}},
			},
		},
		{
			name:  "HasLiveKubernetesPodTemplateIdentityQuery",
			query: HasLiveKubernetesPodTemplateIdentityQuery,
			expected: []scanExpect{
				{qualifier: "fact", kinds: []string{kubernetesPodTemplateFactKind}},
			},
		},
		{
			name:  "hasLiveKubernetesPodTemplateIdentityScopedQuery",
			query: hasLiveKubernetesPodTemplateIdentityScopedQuery,
			expected: []scanExpect{
				{qualifier: "fact", kinds: []string{kubernetesPodTemplateFactKind}},
			},
		},
		{
			name:  "ListLiveKubernetesPodTemplateIdentityMatchesQuery",
			query: ListLiveKubernetesPodTemplateIdentityMatchesQuery,
			expected: []scanExpect{
				{qualifier: "fact", kinds: []string{kubernetesPodTemplateFactKind}},
			},
		},
		{
			name:  "ListLiveKubernetesPodTemplateIdentityMatchesScopedQuery",
			query: ListLiveKubernetesPodTemplateIdentityMatchesScopedQuery,
			expected: []scanExpect{
				{qualifier: "fact", kinds: []string{kubernetesPodTemplateFactKind}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertOneToOneDomainFamilyPruning(t, tc.name, tc.query, tc.expected)
		})
	}
}
