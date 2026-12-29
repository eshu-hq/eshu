// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type recordingHistogram struct {
	noop.Int64Histogram
	values []int64
	attrs  []attribute.Set
}

func (r *recordingHistogram) Record(_ context.Context, value int64, opts ...metric.RecordOption) {
	cfg := metric.NewRecordConfig(opts)
	r.values = append(r.values, value)
	r.attrs = append(r.attrs, cfg.Attributes())
}

func TestListActivePackageOwnershipFacts(t *testing.T) {
	t.Parallel()

	if _, err := ListActivePackageOwnershipFacts(context.Background(), Env{}); err == nil {
		t.Fatal("expected nil DB error")
	}

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	fullPage := makeFactRows("pkg", "package_registry.package", pgshared.ListFactsByKindPageSize, ts)
	tailPage := [][]any{factRow("pkg-tail", "reducer_package_ownership_correlation", ts.Add(time.Hour), `{}`)}
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: fullPage},
			{Data: tailPage},
		},
	}
	got, err := ListActivePackageOwnershipFacts(context.Background(), Env{DB: q})
	if err != nil {
		t.Fatalf("ListActivePackageOwnershipFacts() error = %v", err)
	}
	if len(got) != pgshared.ListFactsByKindPageSize+1 {
		t.Fatalf("len(got) = %d, want %d", len(got), pgshared.ListFactsByKindPageSize+1)
	}
	if q.Queries[0].Query != ListActivePackageOwnershipFactsFirstQuery || len(q.Queries[0].Args) != 1 {
		t.Fatalf("first query mismatch: args=%#v", q.Queries[0].Args)
	}
	if q.Queries[1].Query != ListActivePackageOwnershipFactsCursorQuery || len(q.Queries[1].Args) != 3 {
		t.Fatalf("cursor query mismatch: args=%#v", q.Queries[1].Args)
	}

	for name, resp := range map[string]fake.Rows{
		"query err": {FailWith: errors.New("fail")},
		"scan err":  {Data: [][]any{{"bad"}}},
		"rows err":  {Data: tailPage, IterErr: errors.New("iter")},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, err := ListActivePackageOwnershipFacts(context.Background(), Env{DB: fq}); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}

func TestListActiveInTreeManifestOwners(t *testing.T) {
	t.Parallel()

	if _, err := ListActiveInTreeManifestOwners(context.Background(), Env{}); err == nil {
		t.Fatal("expected nil DB error")
	}

	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"repo-1", "package.json", `{"name":"@acme/web"}`}}},
		},
	}
	got, err := ListActiveInTreeManifestOwners(context.Background(), Env{DB: q})
	if err != nil {
		t.Fatalf("ListActiveInTreeManifestOwners() error = %v", err)
	}
	if len(got) != 1 || got[0].RepoID != "repo-1" || got[0].Ecosystem != "npm" || got[0].PackageName != "@acme/web" || got[0].RelativePath != "package.json" {
		t.Fatalf("got = %+v", got)
	}

	errQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: errors.New("boom")}}}
	if _, err := ListActiveInTreeManifestOwners(context.Background(), Env{DB: errQ}); err == nil {
		t.Fatal("expected query error")
	}
}

func TestListScopeCodeImportFileFactsWithPageSize(t *testing.T) {
	t.Parallel()

	if _, err := ListScopeCodeImportFileFactsWithPageSize(context.Background(), Env{}, "s", "g", 2); err == nil {
		t.Fatal("expected nil DB error")
	}
	qEmpty := &fake.ExecQueryer{}
	if got, err := ListScopeCodeImportFileFactsWithPageSize(context.Background(), Env{DB: qEmpty}, " ", "g", 2); err != nil || got != nil || len(qEmpty.Queries) != 0 {
		t.Fatalf("blank scope = (%v, %v, queries=%d)", got, err, len(qEmpty.Queries))
	}
	if got, err := ListScopeCodeImportFileFactsWithPageSize(context.Background(), Env{DB: qEmpty}, "s", " ", 2); err != nil || got != nil || len(qEmpty.Queries) != 0 {
		t.Fatalf("blank gen = (%v, %v, queries=%d)", got, err, len(qEmpty.Queries))
	}

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	// pageSize <= 0 falls back to default and returns short first page without tail query.
	qShort := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{factRow("f-1", "file", ts, `{}`)}}},
	}
	got, err := ListScopeCodeImportFileFactsWithPageSize(context.Background(), Env{DB: qShort}, " s ", " g ", 0)
	if err != nil || len(got) != 1 || qShort.Queries[0].Args[2] != pgshared.ListFactsByKindPageSize {
		t.Fatalf("short page = (%v, %v, args=%#v)", got, err, qShort.Queries[0].Args)
	}

	// Full first page + empty tail returns firstPage.
	qEmptyTail := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow("f-1", "file", ts, `{}`), factRow("f-2", "file", ts.Add(time.Second), `{}`)}},
			{Data: nil},
		},
	}
	got, err = ListScopeCodeImportFileFactsWithPageSize(context.Background(), Env{DB: qEmptyTail}, "s", "g", 2)
	if err != nil || len(got) != 2 || len(qEmptyTail.Queries) != 2 {
		t.Fatalf("empty tail = (%d, %v, queries=%d)", len(got), err, len(qEmptyTail.Queries))
	}

	// Full first page + 3 tail IDs hydrates in 2 chunks (2 + 1).
	qFull := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow("f-1", "file", ts, `{}`), factRow("f-2", "file", ts.Add(time.Second), `{}`)}},
			{Data: [][]any{{"f-3"}, {"f-4"}, {"f-5"}}},
			{Data: [][]any{factRow("f-3", "file", ts.Add(2*time.Second), `{}`), factRow("f-4", "file", ts.Add(3*time.Second), `{}`)}},
			{Data: [][]any{factRow("f-5", "file", ts.Add(4*time.Second), `{}`)}},
		},
	}
	got, err = ListScopeCodeImportFileFactsWithPageSize(context.Background(), Env{DB: qFull}, "s", "g", 2)
	if err != nil || len(got) != 5 || len(qFull.Queries) != 4 {
		t.Fatalf("multi-chunk = (%d, %v, queries=%d)", len(got), err, len(qFull.Queries))
	}

	// Error propagation across first page, tail keys, and hydration.
	for name, responses := range map[string][]fake.Rows{
		"first query err": {{FailWith: errors.New("e1")}},
		"first scan err":  {{Data: [][]any{{"bad"}}}},
		"first rows err":  {{Data: [][]any{factRow("f-1", "file", ts, `{}`)}, IterErr: errors.New("e1")}},
		"tail query err":  {{Data: [][]any{factRow("f-1", "file", ts, `{}`)}}, {FailWith: errors.New("e2")}},
		"tail scan err":   {{Data: [][]any{factRow("f-1", "file", ts, `{}`)}}, {Data: [][]any{{123}}}},
		"tail rows err":   {{Data: [][]any{factRow("f-1", "file", ts, `{}`)}}, {Data: [][]any{{"f-2"}}, IterErr: errors.New("e2")}},
		"hydr query err":  {{Data: [][]any{factRow("f-1", "file", ts, `{}`)}}, {Data: [][]any{{"f-2"}}}, {FailWith: errors.New("e3")}},
		"hydr scan err":   {{Data: [][]any{factRow("f-1", "file", ts, `{}`)}}, {Data: [][]any{{"f-2"}}}, {Data: [][]any{{"bad"}}}},
		"hydr rows err":   {{Data: [][]any{factRow("f-1", "file", ts, `{}`)}}, {Data: [][]any{{"f-2"}}}, {Data: [][]any{factRow("f-2", "file", ts, `{}`)}, IterErr: errors.New("e3")}},
	} {
		fq := &fake.ExecQueryer{QueryResponses: responses}
		if _, err := ListScopeCodeImportFileFactsWithPageSize(context.Background(), Env{DB: fq}, "s", "g", 1); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}

func TestListActiveContainerImageCIFacts(t *testing.T) {
	t.Parallel()

	if _, err := ListActiveContainerImageCIFacts(context.Background(), Env{}, "repo-1"); err == nil {
		t.Fatal("expected nil DB error")
	}
	qEmpty := &fake.ExecQueryer{}
	if got, err := ListActiveContainerImageCIFacts(context.Background(), Env{DB: qEmpty}, ""); err != nil || got != nil || len(qEmpty.Queries) != 0 {
		t.Fatalf("empty owner = (%v, %v, queries=%d)", got, err, len(qEmpty.Queries))
	}

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	fullPage := makeFactRows("ci", "ci.run", pgshared.ListFactsByKindPageSize, ts)
	tailPage := [][]any{factRow("ci-tail", "ci.artifact", ts.Add(time.Hour), `{}`)}
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: fullPage}, {Data: tailPage}},
	}
	got, err := ListActiveContainerImageCIFacts(context.Background(), Env{DB: q}, "repo-1")
	if err != nil || len(got) != pgshared.ListFactsByKindPageSize+1 {
		t.Fatalf("ListActiveContainerImageCIFacts() = (%d, %v)", len(got), err)
	}
	if q.Queries[0].Args[0] != "repo-1" || q.Queries[0].Args[1] != nil || q.Queries[1].Args[1] == nil {
		t.Fatalf("unexpected args: p0=%#v p1=%#v", q.Queries[0].Args, q.Queries[1].Args)
	}

	for name, resp := range map[string]fake.Rows{
		"query err": {FailWith: errors.New("fail")},
		"scan err":  {Data: [][]any{{"bad"}}},
		"rows err":  {Data: tailPage, IterErr: errors.New("iter")},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, err := ListActiveContainerImageCIFacts(context.Background(), Env{DB: fq}, "repo-1"); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}

func TestListActiveCICDWorkflowImageFacts(t *testing.T) {
	t.Parallel()

	if _, err := ListActiveCICDWorkflowImageFacts(context.Background(), Env{}, []string{"repo-1"}, 10); err == nil {
		t.Fatal("expected nil DB error")
	}
	qEmpty := &fake.ExecQueryer{}
	if got, err := ListActiveCICDWorkflowImageFacts(context.Background(), Env{DB: qEmpty}, []string{" ", ""}, 10); err != nil || got != nil || len(qEmpty.Queries) != 0 {
		t.Fatalf("empty repoIDs = (%v, %v, queries=%d)", got, err, len(qEmpty.Queries))
	}

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	// maxRows <= 0 uses default; exact cap succeeds.
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow("wf-1", "ci.workflow_image_evidence", ts, `{}`)}},
			{Data: [][]any{factRow("wf-1", "ci.workflow_image_evidence", ts, `{}`), factRow("wf-2", "ci.workflow_image_evidence", ts, `{}`)}},
			{Data: [][]any{factRow("wf-1", "ci.workflow_image_evidence", ts, `{}`), factRow("wf-2", "ci.workflow_image_evidence", ts, `{}`), factRow("wf-3", "ci.workflow_image_evidence", ts, `{}`)}},
		},
	}
	got, err := ListActiveCICDWorkflowImageFacts(context.Background(), Env{DB: q}, []string{"repo-b", "repo-a"}, 0)
	if err != nil || len(got) != 1 || q.Queries[0].Args[1] != DefaultMaxActiveCICDWorkflowImageFacts+1 {
		t.Fatalf("default cap = (%d, %v, limit=%v)", len(got), err, q.Queries[0].Args[1])
	}
	got, err = ListActiveCICDWorkflowImageFacts(context.Background(), Env{DB: q}, []string{"repo-a"}, 2)
	if err != nil || len(got) != 2 || q.Queries[1].Args[1] != 3 {
		t.Fatalf("exact cap = (%d, %v, limit=%v)", len(got), err, q.Queries[1].Args[1])
	}
	if _, err := ListActiveCICDWorkflowImageFacts(context.Background(), Env{DB: q}, []string{"repo-a"}, 2); err == nil || !strings.Contains(err.Error(), "exceeds safety cap 2") {
		t.Fatalf("over cap error = %v, want safety cap error", err)
	}

	for name, resp := range map[string]fake.Rows{
		"query err": {FailWith: errors.New("fail")},
		"scan err":  {Data: [][]any{{"bad"}}},
		"rows err":  {Data: [][]any{factRow("wf-1", "ci.workflow_image_evidence", ts, `{}`)}, IterErr: errors.New("iter")},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, err := ListActiveCICDWorkflowImageFacts(context.Background(), Env{DB: fq}, []string{"repo-a"}, 5); err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("%s: expected wrapped error, got %v", name, err)
		}
	}
}

func TestLoadActiveRepositoryFactsUncachedAndTelemetry(t *testing.T) {
	t.Parallel()

	if _, _, err := LoadActiveRepositoryFactsUncached(context.Background(), Env{}); err == nil {
		t.Fatal("expected nil DB error")
	}

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	fullPage := makeFactRows("repo", "repository", pgshared.ListFactsByKindPageSize, ts)
	tailPage := [][]any{factRow("repo-tail", "repository", ts.Add(time.Hour), `{"name":"eshu"}`)}
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: fullPage}, {Data: tailPage}},
	}
	got, payloadBytes, err := LoadActiveRepositoryFactsUncached(context.Background(), Env{DB: q, StaticSnapshot: true})
	if err != nil {
		t.Fatalf("LoadActiveRepositoryFactsUncached() error = %v", err)
	}
	wantBytes := int64(pgshared.ListFactsByKindPageSize*len(`{"ok":true}`) + len(`{"name":"eshu"}`))
	if len(got) != pgshared.ListFactsByKindPageSize+1 || payloadBytes != wantBytes {
		t.Fatalf("got=(%d, %d), want (%d, %d)", len(got), payloadBytes, pgshared.ListFactsByKindPageSize+1, wantBytes)
	}
	if !strings.Contains(q.Queries[0].Query, "image://derived/%") {
		t.Fatalf("expected StaticSnapshot derived exclusion in query: %s", q.Queries[0].Query)
	}

	for name, resp := range map[string]fake.Rows{
		"query err": {FailWith: errors.New("fail")},
		"scan err":  {Data: [][]any{{"bad"}}},
		"rows err":  {Data: tailPage, IterErr: errors.New("iter")},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, _, err := LoadActiveRepositoryFactsUncached(context.Background(), Env{DB: fq}); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}

	// Telemetry recording: nil instruments is a no-op; known vs unknown domain labels.
	RecordRepositoryCatalogLoad(context.Background(), Env{}, 3, 42)
	rowsHist := &recordingHistogram{}
	bytesHist := &recordingHistogram{}
	inst := &telemetry.Instruments{
		RepositoryCatalogLoadRows:  rowsHist,
		RepositoryCatalogLoadBytes: bytesHist,
	}
	knownCtx := telemetry.ContextWithRepositoryCatalogDomain(context.Background(), string(reducercontract.DomainSupplyChainImpact))
	RecordRepositoryCatalogLoad(knownCtx, Env{Instruments: inst}, 5, 128)
	unknownCtx := telemetry.ContextWithRepositoryCatalogDomain(context.Background(), "not_a_domain")
	RecordRepositoryCatalogLoad(unknownCtx, Env{Instruments: inst}, 2, 64)

	if len(rowsHist.values) != 2 || rowsHist.values[0] != 5 || rowsHist.values[1] != 2 {
		t.Fatalf("rowsHist.values = %v", rowsHist.values)
	}
	if len(bytesHist.values) != 2 || bytesHist.values[0] != 128 || bytesHist.values[1] != 64 {
		t.Fatalf("bytesHist.values = %v", bytesHist.values)
	}
	if v, ok := rowsHist.attrs[0].Value(attribute.Key(telemetry.MetricDimensionDomain)); !ok || v.AsString() != string(reducercontract.DomainSupplyChainImpact) {
		t.Fatalf("known domain attr = (%v, %v)", v, ok)
	}
	if v, ok := rowsHist.attrs[1].Value(attribute.Key(telemetry.MetricDimensionDomain)); !ok || v.AsString() != "unknown" {
		t.Fatalf("unknown domain attr = (%v, %v)", v, ok)
	}
}

func TestContainerImageSLSAAndContentEntityLoaders(t *testing.T) {
	t.Parallel()

	if _, err := LoadActiveContainerImageSLSAFactsUncached(context.Background(), Env{}); err == nil {
		t.Fatal("expected nil DB error for SLSA")
	}
	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	fullPage := makeFactRows("slsa", "attestation.slsa_provenance", pgshared.ListFactsByKindPageSize, ts)
	tailPage := [][]any{factRow("slsa-tail", "attestation.statement", ts.Add(time.Hour), `{}`)}
	qSLSA := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: fullPage}, {Data: tailPage}}}
	got, err := LoadActiveContainerImageSLSAFactsUncached(context.Background(), Env{DB: qSLSA})
	if err != nil || len(got) != pgshared.ListFactsByKindPageSize+1 || qSLSA.Queries[0].Args[0] != nil || qSLSA.Queries[1].Args[0] == nil {
		t.Fatalf("SLSA = (%d, %v)", len(got), err)
	}
	for name, resp := range map[string]fake.Rows{
		"query err": {FailWith: errors.New("fail")},
		"scan err":  {Data: [][]any{{"bad"}}},
		"rows err":  {Data: tailPage, IterErr: errors.New("iter")},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, err := LoadActiveContainerImageSLSAFactsUncached(context.Background(), Env{DB: fq}); err == nil {
			t.Fatalf("SLSA %s: expected error", name)
		}
	}

	if _, err := ListScopeContainerImageContentEntityFactsWithPageSize(context.Background(), Env{}, "s", "g", 2); err == nil {
		t.Fatal("expected nil DB error for content entity")
	}
	qEmpty := &fake.ExecQueryer{}
	if got, err := ListScopeContainerImageContentEntityFactsWithPageSize(context.Background(), Env{DB: qEmpty}, " ", "g", 2); err != nil || got != nil {
		t.Fatalf("blank scope = (%v, %v)", got, err)
	}
	if got, err := ListScopeContainerImageContentEntityFactsWithPageSize(context.Background(), Env{DB: qEmpty}, "s", " ", 2); err != nil || got != nil {
		t.Fatalf("blank gen = (%v, %v)", got, err)
	}

	qShort := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}}}}
	got, err = ListScopeContainerImageContentEntityFactsWithPageSize(context.Background(), Env{DB: qShort}, "s", "g", 0)
	if err != nil || len(got) != 1 || qShort.Queries[0].Args[2] != pgshared.ListFactsByKindPageSize {
		t.Fatalf("short content entity = (%d, %v)", len(got), err)
	}

	qEmptyTail := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}},
			{Data: nil},
		},
	}
	got, err = ListScopeContainerImageContentEntityFactsWithPageSize(context.Background(), Env{DB: qEmptyTail}, "s", "g", 1)
	if err != nil || len(got) != 1 || len(qEmptyTail.Queries) != 2 {
		t.Fatalf("empty tail content entity = (%d, %v, queries=%d)", len(got), err, len(qEmptyTail.Queries))
	}

	qFull := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`), factRow("ce-2", "content_entity", ts.Add(time.Second), `{}`)}},
			{Data: [][]any{{"ce-3"}, {"ce-4"}, {"ce-5"}}},
			{Data: [][]any{factRow("ce-3", "content_entity", ts.Add(2*time.Second), `{}`), factRow("ce-4", "content_entity", ts.Add(3*time.Second), `{}`)}},
			{Data: [][]any{factRow("ce-5", "content_entity", ts.Add(4*time.Second), `{}`)}},
		},
	}
	got, err = ListScopeContainerImageContentEntityFactsWithPageSize(context.Background(), Env{DB: qFull}, "s", "g", 2)
	if err != nil || len(got) != 5 || len(qFull.Queries) != 4 {
		t.Fatalf("multi-chunk content entity = (%d, %v, queries=%d)", len(got), err, len(qFull.Queries))
	}

	for name, responses := range map[string][]fake.Rows{
		"first query err": {{FailWith: errors.New("e1")}},
		"first scan err":  {{Data: [][]any{{"bad"}}}},
		"first rows err":  {{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}, IterErr: errors.New("e1")}},
		"tail query err":  {{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}}, {FailWith: errors.New("e2")}},
		"tail scan err":   {{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}}, {Data: [][]any{{123}}}},
		"tail rows err":   {{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}}, {Data: [][]any{{"ce-2"}}, IterErr: errors.New("e2")}},
		"hydr query err":  {{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}}, {Data: [][]any{{"ce-2"}}}, {FailWith: errors.New("e3")}},
		"hydr scan err":   {{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}}, {Data: [][]any{{"ce-2"}}}, {Data: [][]any{{"bad"}}}},
		"hydr rows err":   {{Data: [][]any{factRow("ce-1", "content_entity", ts, `{}`)}}, {Data: [][]any{{"ce-2"}}}, {Data: [][]any{factRow("ce-2", "content_entity", ts, `{}`)}, IterErr: errors.New("e3")}},
	} {
		fq := &fake.ExecQueryer{QueryResponses: responses}
		if _, err := ListScopeContainerImageContentEntityFactsWithPageSize(context.Background(), Env{DB: fq}, "s", "g", 1); err == nil {
			t.Fatalf("content entity %s: expected error", name)
		}
	}
}
