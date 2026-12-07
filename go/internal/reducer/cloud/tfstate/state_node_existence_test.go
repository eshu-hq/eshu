// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type stubGraphQueryRunner struct {
	calls []struct {
		cypher string
		params map[string]any
	}
	rows []map[string]any
	err  error
}

func (s *stubGraphQueryRunner) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	s.calls = append(s.calls, struct {
		cypher string
		params map[string]any
	}{cypher: cypher, params: params})
	if s.err != nil {
		return nil, s.err
	}
	return s.rows, nil
}

func TestGraphStateNodeExistenceLookupQueriesDistinctSortedUIDs(t *testing.T) {
	t.Parallel()

	runner := &stubGraphQueryRunner{
		rows: []map[string]any{
			{"existing_uid": "tsr-b"},
			{"existing_uid": ""},
			{},
		},
	}
	lookup := GraphStateNodeExistenceLookup{Graph: runner}

	got, err := lookup.ExistingTerraformStateResourceUIDs(context.Background(), []string{"tsr-b", "", "  ", "tsr-a", "tsr-b"})
	if err != nil {
		t.Fatalf("ExistingTerraformStateResourceUIDs() error = %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("Run calls = %d, want 1", len(runner.calls))
	}
	call := runner.calls[0]
	for _, want := range []string{
		"UNWIND $candidate_uids AS candidate_uid",
		"MATCH (node:TerraformStateResource {uid: candidate_uid})",
		"RETURN node.uid AS existing_uid",
	} {
		if !strings.Contains(call.cypher, want) {
			t.Fatalf("cypher missing %q:\n%s", want, call.cypher)
		}
	}
	if !reflect.DeepEqual(call.params["candidate_uids"], []any{"tsr-a", "tsr-b"}) {
		t.Fatalf("candidate_uids = %#v, want [tsr-a tsr-b]", call.params["candidate_uids"])
	}
	if !reflect.DeepEqual(got, map[string]struct{}{"tsr-b": {}}) {
		t.Fatalf("existing = %#v, want {tsr-b}", got)
	}
}

func TestGraphStateNodeExistenceLookupEmptyNilAndErrorGuards(t *testing.T) {
	t.Parallel()

	runner := &stubGraphQueryRunner{}
	lookup := GraphStateNodeExistenceLookup{Graph: runner}
	if got, err := lookup.ExistingTerraformStateResourceUIDs(context.Background(), []string{"", "  "}); err != nil || len(got) != 0 {
		t.Fatalf("empty input = (%v, %v), want (nil, nil)", got, err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("empty input should issue zero queries, got %d", len(runner.calls))
	}

	if _, err := (GraphStateNodeExistenceLookup{}).ExistingTerraformStateResourceUIDs(context.Background(), []string{"tsr-1"}); err == nil {
		t.Fatal("nil Graph must return wiring error")
	}

	sentinel := errors.New("neo4j unavailable")
	errRunner := &stubGraphQueryRunner{err: sentinel}
	_, err := (GraphStateNodeExistenceLookup{Graph: errRunner}).ExistingTerraformStateResourceUIDs(context.Background(), []string{"tsr-1"})
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, sentinel)
	}
}
