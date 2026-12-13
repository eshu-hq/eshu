// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fields_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/fields"
)

func decode(t *testing.T, raw string) any {
	t.Helper()
	var out any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out
}

func TestProject(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		paths    []string
		in, want string
	}{
		"rows keep control keys and side metadata": {
			paths: []string{"id", "meta.kind"},
			in:    `{"results":[{"id":1,"body":"b","meta":{"kind":"k","x":1}}],"count":1,"offset":0,"source":"graph","pagination":{"mode":"offset"}}`,
			want:  `{"results":[{"id":1,"meta":{"kind":"k"}}],"count":1,"offset":0,"source":"graph","pagination":{"mode":"offset"}}`,
		},
		"budget and clip markers survive": {
			paths: []string{"id"},
			in:    `{"results":[{"id":1,"body":"b","page_position":3,"source_cache_clipped":true,"docstring_clipped":true}]}`,
			want:  `{"results":[{"id":1,"page_position":3,"source_cache_clipped":true,"docstring_clipped":true}]}`,
		},
		"rank walk rows keep the cursor identity": {
			paths: []string{"name"},
			in:    `{"results":[{"entity_id":"e","name":"n","body":"b"}],"rank_walk":{"next_cursor":"c"}}`,
			want:  `{"results":[{"entity_id":"e","name":"n"}],"rank_walk":{"next_cursor":"c"}}`,
		},
		"nested arrays project each element": {
			paths: []string{"evidence.kind"},
			in:    `{"findings":[{"evidence":[{"kind":"a","x":1},{"kind":"b"}],"y":2}]}`,
			want:  `{"findings":[{"evidence":[{"kind":"a"},{"kind":"b"}]}]}`,
		},
		"single item selects top-level fields": {
			paths: []string{"story", "repo.name"},
			in:    `{"story":"s","repo":{"name":"n","id":"i"},"dependencies":[{"id":1}],"truncated":false}`,
			want:  `{"story":"s","repo":{"name":"n"},"truncated":false}`,
		},
		"hints are rows when they are the only collection": {
			paths: []string{"id"},
			in:    `{"hints":[{"id":1,"body":"b"}],"count":1}`,
			want:  `{"hints":[{"id":1}],"count":1}`,
		},
		"hints beside rows are preserved": {
			paths: []string{"id"},
			in:    `{"results":[{"id":1,"body":"b"}],"hints":[{"note":"n"}]}`,
			want:  `{"results":[{"id":1}],"hints":[{"note":"n"}]}`,
		},
		"bucketed rows are projected, never dropped": {
			paths: []string{"id"},
			in:    `{"candidate_buckets":{"unknown":[{"id":1,"body":"b"}],"suppressed":[{"id":2,"body":"b"}],"dead":[]},"repo_id":"r","truncated":true}`,
			want:  `{"candidate_buckets":{"unknown":[{"id":1}],"suppressed":[{"id":2}],"dead":[]},"repo_id":"r","truncated":true}`,
		},
		"a selection matching nothing leaves a rowless response unchanged": {
			paths: []string{"nope"},
			in:    `{"story":{"name":"n"},"nested":{"rows":[{"id":1}]},"truncated":false}`,
			want:  `{"story":{"name":"n"},"nested":{"rows":[{"id":1}]},"truncated":false}`,
		},
		"top-level array": {
			paths: []string{"id"},
			in:    `[{"id":1,"body":"b"}]`,
			want:  `[{"id":1}]`,
		},
	} {
		set, err := fields.Parse(test.paths)
		if err != nil {
			t.Fatalf("%s: Parse() error = %v", name, err)
		}
		input := decode(t, test.in)
		got, _ := json.Marshal(set.Project(input))
		want, _ := json.Marshal(decode(t, test.want))
		if string(got) != string(want) {
			t.Errorf("%s: Project() = %s, want %s", name, got, want)
		}
		after, _ := json.Marshal(input)
		before, _ := json.Marshal(decode(t, test.in))
		if string(after) != string(before) {
			t.Errorf("%s: Project mutated its input: %s", name, after)
		}
	}
}

func TestParseRejectsMalformedPaths(t *testing.T) {
	t.Parallel()

	many := make([]string, fields.MaxFields+1)
	for i := range many {
		many[i] = "a"
	}
	for _, paths := range [][]string{{""}, {"a b"}, {"a..b"}, {".a"}, {"a."}, {"a.b.c.d.e"}, many, {strings.Repeat("a", 200)}} {
		if _, err := fields.Parse(paths); err == nil {
			t.Errorf("Parse(%.60q) error = nil, want rejection", paths)
		}
	}
	set, err := fields.Parse(nil)
	if err != nil || !set.Empty() {
		t.Fatalf("Parse(nil) = %v, %v, want an empty set", set, err)
	}
}

func TestFromRequest(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest("GET", "/x?fields=id,%20meta.kind&fields=name", nil)
	set, err := fields.FromRequest(request)
	if err != nil {
		t.Fatalf("FromRequest() error = %v", err)
	}
	got, _ := json.Marshal(set.Project(decode(t, `[{"id":1,"name":"n","meta":{"kind":"k","x":1},"z":1}]`)))
	if want := `[{"id":1,"meta":{"kind":"k"},"name":"n"}]`; string(got) != want {
		t.Fatalf("projected = %s, want %s", got, want)
	}
	if set, err := fields.FromRequest(httptest.NewRequest("GET", "/x?fields=", nil)); err != nil || !set.Empty() {
		t.Fatalf("blank fields = %v, %v, want empty", set, err)
	}
}
