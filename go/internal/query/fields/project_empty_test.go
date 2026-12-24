// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fields_test

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/fields"
)

func TestProjectUnmatchedPathsAndEmptyCollections(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		paths    []string
		in, want string
	}{
		"unmatched nested object is omitted from a row": {
			paths: []string{"id", "meta.missing"},
			in:    `{"results":[{"id":1,"meta":{"kind":"k"}}],"count":1}`,
			want:  `{"results":[{"id":1}],"count":1}`,
		},
		"unmatched nested list is omitted from a row": {
			paths: []string{"id", "evidence.missing"},
			in:    `{"results":[{"id":1,"evidence":[{"kind":"a"}]}]}`,
			want:  `{"results":[{"id":1}]}`,
		},
		"a partly matched list keeps its length": {
			paths: []string{"evidence.kind"},
			in:    `{"results":[{"evidence":[{"kind":"a"},{"x":1}]}]}`,
			want:  `{"results":[{"evidence":[{"kind":"a"},{}]}]}`,
		},
		"an empty source list stays": {
			paths: []string{"evidence.kind"},
			in:    `{"results":[{"evidence":[]}]}`,
			want:  `{"results":[{"evidence":[]}]}`,
		},
		"rowless response with no matching leaf is unchanged": {
			paths: []string{"story.missing"},
			in:    `{"story":{"name":"n"},"repo_id":"r","truncated":false}`,
			want:  `{"story":{"name":"n"},"repo_id":"r","truncated":false}`,
		},
		"empty collection survives a top-level key collision": {
			paths: []string{"repo_id", "name"},
			in:    `{"results":[],"count":0,"repo_id":"r1"}`,
			want:  `{"results":[],"count":0,"repo_id":"r1"}`,
		},
		"empty collection survives a top-level-only selection": {
			paths: []string{"repo_id"},
			in:    `{"results":[],"count":0,"repo_id":"r1","note":"n"}`,
			want:  `{"results":[],"count":0,"repo_id":"r1"}`,
		},
		"a requested empty collection counts as a match": {
			paths: []string{"results"},
			in:    `{"results":[],"count":0,"repo_id":"r1"}`,
			want:  `{"results":[],"count":0}`,
		},
		"rows under an unknown key are not a collection": {
			paths: []string{"repo_id"},
			in:    `{"things":[{"id":1}],"repo_id":"r1","note":"n"}`,
			want:  `{"repo_id":"r1"}`,
		},
		"empty buckets survive a top-level-only selection": {
			paths: []string{"repo_id"},
			in:    `{"candidate_buckets":{"dead":[]},"repo_id":"r1","note":"n"}`,
			want:  `{"candidate_buckets":{"dead":[]},"repo_id":"r1"}`,
		},
		"sparse row field beside a top-level key keeps rows": {
			paths: []string{"repo_id", "name"},
			in:    `{"results":[{"id":1}],"count":1,"repo_id":"r1"}`,
			want:  `{"results":[{}],"count":1,"repo_id":"r1"}`,
		},
		"control key beside a top-level root still selects top level": {
			paths: []string{"story", "truncated"},
			in:    `{"story":"s","dependencies":[{"id":1}],"truncated":false}`,
			want:  `{"story":"s","truncated":false}`,
		},
	} {
		set, err := fields.Parse(test.paths)
		if err != nil {
			t.Fatalf("%s: Parse() error = %v", name, err)
		}
		got, _ := json.Marshal(set.Project(decode(t, test.in)))
		want, _ := json.Marshal(decode(t, test.want))
		if string(got) != string(want) {
			t.Errorf("%s: Project() = %s, want %s", name, got, want)
		}
	}
}
