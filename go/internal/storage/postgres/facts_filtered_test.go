// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestFactStoreListFactsByKindFiltersFactKinds(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{{
					"fact-1",
					"scope-123",
					"generation-456",
					"content_entity",
					"content_entity:repo-1:entity-1",
					"1.0.0",
					"git",
					int64(0),
					"unknown",
					"git",
					"fact-key",
					"file:///repo/path/main.go",
					"record-123",
					time.Date(2026, time.April, 28, 8, 0, 0, 0, time.UTC),
					false,
					[]byte(`{"repo_id":"repo-1","entity_id":"entity-1"}`),
				}},
			},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKind(
		context.Background(),
		"scope-123",
		"generation-456",
		[]string{"repository", "content_entity"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v, want nil", err)
	}
	if got, want := len(loaded), 1; got != want {
		t.Fatalf("ListFactsByKind() len = %d, want %d", got, want)
	}
	if got, want := loaded[0].FactKind, "content_entity"; got != want {
		t.Fatalf("ListFactsByKind()[0].FactKind = %q, want %q", got, want)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	query := db.queries[0].query
	if !strings.Contains(query, "domain_family = ANY($3::text[])") {
		t.Fatalf("query = %q, want domain_family ANY filter", query)
	}
	if !strings.Contains(query, "fact_kind = ANY($4::text[])") {
		t.Fatalf("query = %q, want fact_kind ANY filter", query)
	}
	if !strings.Contains(query, "ORDER BY observed_at ASC, fact_id ASC") {
		t.Fatalf("query = %q, want stable fact ordering", query)
	}
	families, ok := db.queries[0].args[2].([]string)
	if !ok {
		t.Fatalf("third query arg type = %T, want []string", db.queries[0].args[2])
	}
	if got, want := strings.Join(families, ","), "code"; got != want {
		t.Fatalf("domain family arg = %q, want %q", got, want)
	}
	kinds, ok := db.queries[0].args[3].([]string)
	if !ok {
		t.Fatalf("fourth query arg type = %T, want []string", db.queries[0].args[3])
	}
	if got, want := strings.Join(kinds, ","), "repository,content_entity"; got != want {
		t.Fatalf("fact kind arg = %q, want %q", got, want)
	}
}

func TestFactStoreListFactsByKindUsesFactBatchSizedPages(t *testing.T) {
	t.Parallel()

	firstPage := makeFactRowsForListFactsByKind(factBatchSize, 0)
	secondPage := makeFactRowsForListFactsByKind(1, factBatchSize)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: firstPage},
			{rows: secondPage},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKind(
		context.Background(),
		"scope-123",
		"generation-456",
		[]string{"file"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v, want nil", err)
	}
	if got, want := len(loaded), factBatchSize+1; got != want {
		t.Fatalf("ListFactsByKind() len = %d, want %d", got, want)
	}
	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	// The first page binds no cursor, so it runs the cursor-free statement and
	// its limit is $5. Only the pages after it carry a cursor. Keeping the two
	// statements apart is what lets Postgres use the row comparison as an index
	// qual under a generic plan (#6154).
	if !strings.Contains(db.queries[0].query, "LIMIT $5") {
		t.Fatalf("first page missing page limit:\n%s", db.queries[0].query)
	}
	if got, want := len(db.queries[0].args), 5; got != want {
		t.Fatalf("first page arg count = %d, want %d", got, want)
	}
	if got, want := db.queries[0].args[4], factBatchSize; got != want {
		t.Fatalf("first page size arg = %v, want %d", got, want)
	}

	for _, call := range db.queries[1:] {
		if !strings.Contains(call.query, "LIMIT $7") {
			t.Fatalf("cursor page missing page limit:\n%s", call.query)
		}
		if !strings.Contains(call.query, "(observed_at, fact_id) > ($5::timestamptz, $6::text)") {
			t.Fatalf("cursor page missing stable cursor:\n%s", call.query)
		}
		if got, want := call.args[6], factBatchSize; got != want {
			t.Fatalf("page size arg = %v, want %d", got, want)
		}
	}
	if got, want := db.queries[1].args[4], loaded[factBatchSize-1].ObservedAt; got != want {
		t.Fatalf("second page cursor timestamp = %v, want %v", got, want)
	}
	if got, want := db.queries[1].args[5], loaded[factBatchSize-1].FactID; got != want {
		t.Fatalf("second page cursor fact ID = %v, want %v", got, want)
	}
}

func TestFactStoreListFactsByKindAndPayloadValueFiltersTopLevelPayloadValues(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{{
					"fact-1",
					"scope-123",
					"generation-456",
					"content_entity",
					"content_entity:repo-1:entity-1",
					"1.0.0",
					"git",
					int64(0),
					"unknown",
					"git",
					"fact-key",
					"file:///repo/path/main.go",
					"record-123",
					time.Date(2026, time.April, 28, 8, 0, 0, 0, time.UTC),
					false,
					[]byte(`{"repo_id":"repo-1","entity_id":"entity-1","entity_type":"Class"}`),
				}},
			},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKindAndPayloadValue(
		context.Background(),
		"scope-123",
		"generation-456",
		"content_entity",
		"entity_type",
		[]string{"Class", "Function"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKindAndPayloadValue() error = %v, want nil", err)
	}
	if got, want := len(loaded), 1; got != want {
		t.Fatalf("ListFactsByKindAndPayloadValue() len = %d, want %d", got, want)
	}
	query := db.queries[0].query
	if !strings.Contains(query, "domain_family = $3") {
		t.Fatalf("query = %q, want domain_family equality filter", query)
	}
	if !strings.Contains(query, "fact_kind = $4") {
		t.Fatalf("query = %q, want single fact kind filter", query)
	}
	if !strings.Contains(query, "payload ->> $5 = ANY($6::text[])") {
		t.Fatalf("query = %q, want payload value allowlist", query)
	}
	if got, want := db.queries[0].args[2], "code"; got != want {
		t.Fatalf("domain family arg = %v, want %q", got, want)
	}
	if got, want := db.queries[0].args[4], "entity_type"; got != want {
		t.Fatalf("payload key arg = %v, want %q", got, want)
	}
	values, ok := db.queries[0].args[5].([]string)
	if !ok {
		t.Fatalf("payload values arg type = %T, want []string", db.queries[0].args[5])
	}
	if got, want := strings.Join(values, ","), "Class,Function"; got != want {
		t.Fatalf("payload values arg = %q, want %q", got, want)
	}
}

func makeFactRowsForListFactsByKind(count int, offset int) [][]any {
	rows := make([][]any, 0, count)
	base := time.Date(2026, time.April, 28, 8, 0, 0, 0, time.UTC)
	for i := 0; i < count; i++ {
		n := offset + i
		rows = append(rows, []any{
			"fact-" + time.Unix(int64(n), 0).UTC().Format("150405"),
			"scope-123",
			"generation-456",
			"file",
			"file:repo-1:path",
			"1.0.0",
			"git",
			int64(0),
			"unknown",
			"git",
			"fact-key",
			"file:///repo/path/main.go",
			"record-123",
			base.Add(time.Duration(n) * time.Second),
			false,
			[]byte(`{"repo_id":"repo-1","relative_path":"main.go"}`),
		})
	}
	return rows
}

func TestDomainFamiliesForFactKinds(t *testing.T) {
	t.Parallel()

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		got, err := domainFamiliesForFactKinds(nil)
		if err != nil {
			t.Fatalf("domainFamiliesForFactKinds(nil) error = %v, want nil", err)
		}
		if len(got) != 0 {
			t.Fatalf("domainFamiliesForFactKinds(nil) = %v, want empty", got)
		}
	})

	t.Run("single family deduplicated", func(t *testing.T) {
		t.Parallel()
		got, err := domainFamiliesForFactKinds([]string{"content_entity", "repository", "file"})
		if err != nil {
			t.Fatalf("domainFamiliesForFactKinds() error = %v, want nil", err)
		}
		if want := []string{"code"}; !slices.Equal(got, want) {
			t.Fatalf("domainFamiliesForFactKinds() = %v, want %v", got, want)
		}
	})

	t.Run("multi family deduplicated and sorted", func(t *testing.T) {
		t.Parallel()
		got, err := domainFamiliesForFactKinds([]string{
			"vulnerability.cve",
			"file",
			"documentation_document",
			"content_entity",
			"vulnerability.affected_package",
		})
		if err != nil {
			t.Fatalf("domainFamiliesForFactKinds() error = %v, want nil", err)
		}
		if want := []string{"code", "documentation", "supply_chain"}; !slices.Equal(got, want) {
			t.Fatalf("domainFamiliesForFactKinds() = %v, want %v", got, want)
		}
	})

	t.Run("unknown kind fails closed", func(t *testing.T) {
		t.Parallel()
		_, err := domainFamiliesForFactKinds([]string{"file", "synthetic.unmapped_kind"})
		if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
			t.Fatalf("domainFamiliesForFactKinds(unknown) error = %v, want ErrUnknownFactDomainFamily", err)
		}
	})

	t.Run("blank kind fails closed", func(t *testing.T) {
		t.Parallel()
		_, err := domainFamiliesForFactKinds([]string{"   "})
		if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
			t.Fatalf("domainFamiliesForFactKinds(blank) error = %v, want ErrUnknownFactDomainFamily", err)
		}
	})
}

func TestFactStoreListFactsByKindMultiFamilyAndUnknownFailClosed(t *testing.T) {
	t.Parallel()

	t.Run("multi family sorted deduplicated arg", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: nil}},
		}
		store := NewFactStore(db)
		_, err := store.ListFactsByKind(
			context.Background(),
			"scope-123",
			"generation-456",
			[]string{"vulnerability.cve", "file", "documentation_document", "content_entity"},
		)
		if err != nil {
			t.Fatalf("ListFactsByKind() error = %v, want nil", err)
		}
		if len(db.queries) != 1 {
			t.Fatalf("query count = %d, want 1", len(db.queries))
		}
		families, ok := db.queries[0].args[2].([]string)
		if !ok {
			t.Fatalf("domain_family arg type = %T, want []string", db.queries[0].args[2])
		}
		if want := []string{"code", "documentation", "supply_chain"}; !slices.Equal(families, want) {
			t.Fatalf("domain_family arg = %v, want %v", families, want)
		}
	})

	t.Run("unknown kind fails closed without querying", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{}
		store := NewFactStore(db)
		_, err := store.ListFactsByKind(
			context.Background(),
			"scope-123",
			"generation-456",
			[]string{"file", "synthetic.unmapped_kind"},
		)
		if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
			t.Fatalf("ListFactsByKind(unknown) error = %v, want ErrUnknownFactDomainFamily", err)
		}
		if len(db.queries) != 0 {
			t.Fatalf("query count = %d, want 0 on unknown kind", len(db.queries))
		}
	})

	t.Run("payload value unknown kind fails closed without querying", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{}
		store := NewFactStore(db)
		_, err := store.ListFactsByKindAndPayloadValue(
			context.Background(),
			"scope-123",
			"generation-456",
			"synthetic.unmapped_kind",
			"entity_type",
			[]string{"Class"},
		)
		if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
			t.Fatalf("ListFactsByKindAndPayloadValue(unknown) error = %v, want ErrUnknownFactDomainFamily", err)
		}
		if len(db.queries) != 0 {
			t.Fatalf("query count = %d, want 0 on unknown kind", len(db.queries))
		}
	})
}
