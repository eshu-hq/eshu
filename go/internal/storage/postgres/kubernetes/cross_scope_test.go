// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingQueryer struct {
	queries []string
	args    [][]any
	err     error
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if q.err != nil {
		return nil, q.err
	}
	return &fakeRows{}, nil
}

func TestLookupAWSResourcesBindsCleanKeysAndTypes(t *testing.T) {
	t.Parallel()
	q := &recordingQueryer{}
	store := NewCrossScopeStore(q)
	if _, err := store.LookupAWSResources(t.Context(), []string{" i-2", "i-1", "i-2", ""}, []string{"aws_ec2_instance"}); err != nil {
		t.Fatalf("LookupAWSResources() error = %v", err)
	}
	if len(q.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(q.queries))
	}
	if got := []string(q.args[0][0].(array.StringArray)); !slices.Equal(got, []string{"i-1", "i-2"}) {
		t.Errorf("keys = %v, want trimmed, deduped, sorted [i-1 i-2]", got)
	}
	for _, fragment := range []string{
		"fact.fact_kind = 'aws_resource'",
		"eshu_aws_resource_target_keys_v1(fact.payload) && $1::text[]",
		"s.active_generation_id = fact.generation_id",
		"g.status = 'active'",
		"fact.is_tombstone = FALSE",
	} {
		if !strings.Contains(q.queries[0], fragment) {
			t.Errorf("aws lookup SQL lacks %q", fragment)
		}
	}
}

func TestLookupsSkipTheQueryWithoutKeys(t *testing.T) {
	t.Parallel()
	q := &recordingQueryer{}
	store := NewCrossScopeStore(q)
	if got, err := store.LookupAWSResources(t.Context(), nil, []string{"aws_ec2_instance"}); err != nil || got != nil {
		t.Fatalf("empty aws lookup = %v, %v", got, err)
	}
	if got, err := store.LookupDNSRecords(t.Context(), []string{" "}, nil, []string{"A"}); err != nil || got != nil {
		t.Fatalf("empty dns lookup = %v, %v", got, err)
	}
	if len(q.queries) != 0 {
		t.Fatalf("queries = %d, want none", len(q.queries))
	}
}

func TestLookupsWrapQueryErrors(t *testing.T) {
	t.Parallel()
	cause := errors.New("connection reset")
	store := NewCrossScopeStore(&recordingQueryer{err: cause})
	if _, err := store.LookupAWSResources(t.Context(), []string{"i-1"}, []string{"aws_ec2_instance"}); !errors.Is(err, cause) {
		t.Errorf("aws lookup error = %v, want wrapped cause", err)
	}
	if _, err := store.LookupDNSRecords(t.Context(), []string{"a.example.com"}, nil, []string{"A"}); !errors.Is(err, cause) {
		t.Errorf("dns lookup error = %v, want wrapped cause", err)
	}
	if _, err := NewCrossScopeStore(nil).LookupAWSResources(t.Context(), []string{"i-1"}, []string{"t"}); err == nil {
		t.Error("nil database error = nil, want rejection")
	}
}

func TestLookupDNSRecordsBindsNamesAliasesAndTypes(t *testing.T) {
	t.Parallel()
	q := &recordingQueryer{}
	if _, err := NewCrossScopeStore(q).LookupDNSRecords(t.Context(),
		[]string{"api.example.com"}, []string{"k8s-lb.elb.amazonaws.com"}, []string{"CNAME", "A"}); err != nil {
		t.Fatalf("LookupDNSRecords() error = %v", err)
	}
	if got := []string(q.args[0][2].(array.StringArray)); !slices.Equal(got, []string{"A", "CNAME"}) {
		t.Errorf("record types = %v", got)
	}
	if strings.Contains(q.queries[0], "r.targets &&") || strings.Contains(q.queries[0], "ANY(r.targets") {
		t.Error("dns lookup must not search targets[]; only indexed name and alias predicates")
	}
}

func TestNormalizeHostnameMatchesTheDNSStoreNormalizer(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{" API.Example.COM. ", "a.b", "", "x.", "*.Wild.example.com"} {
		if got, want := NormalizeHostname(raw), clouddns.NormalizeDNSName(raw); got != want {
			t.Errorf("NormalizeHostname(%q) = %q, clouddns.NormalizeDNSName = %q", raw, got, want)
		}
	}
}
