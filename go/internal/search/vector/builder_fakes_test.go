// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package vector

import (
	"context"

	searchdocs "github.com/eshu-hq/eshu/go/internal/search/docs"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
)

// Test fakes and helpers for builder_test.go, split out for the 500-line cap.

type recordingDocumentStore struct {
	filter         search.EshuSearchDocumentFilter
	filters        []search.EshuSearchDocumentFilter
	pendingFilter  search.EshuSearchVectorDocumentFilter
	pendingFilters []search.EshuSearchVectorDocumentFilter
	rows           []search.EshuSearchDocumentRow
	pendingRows    []search.EshuSearchDocumentRow
	pages          [][]search.EshuSearchDocumentRow
}

func (s *recordingDocumentStore) ListActiveDocuments(
	_ context.Context,
	filter search.EshuSearchDocumentFilter,
) ([]search.EshuSearchDocumentRow, error) {
	s.filter = filter
	s.filters = append(s.filters, filter)
	if len(s.pages) > 0 {
		page := s.pages[0]
		s.pages = s.pages[1:]
		return append([]search.EshuSearchDocumentRow(nil), page...), nil
	}
	return pageSearchDocumentRows(s.rows, filter.Offset, filter.Limit), nil
}

type recordingPendingDocumentStore struct {
	recordingDocumentStore
}

func (s *recordingPendingDocumentStore) ListPendingVectorDocuments(
	_ context.Context,
	filter search.EshuSearchVectorDocumentFilter,
) ([]search.EshuSearchDocumentRow, error) {
	s.pendingFilter = filter
	s.pendingFilters = append(s.pendingFilters, filter)
	return pageSearchDocumentRows(s.pendingRows, 0, filter.Limit), nil
}

type generationSwitchingDocumentStore struct {
	filters []search.EshuSearchDocumentFilter
	oldRows []search.EshuSearchDocumentRow
	newRows []search.EshuSearchDocumentRow
}

func (s *generationSwitchingDocumentStore) ListActiveDocuments(
	_ context.Context,
	filter search.EshuSearchDocumentFilter,
) ([]search.EshuSearchDocumentRow, error) {
	s.filters = append(s.filters, filter)
	if filter.GenerationID == "gen-old" {
		return pageSearchDocumentRows(s.oldRows, filter.Offset, filter.Limit), nil
	}
	if filter.GenerationID == "gen-new" {
		return pageSearchDocumentRows(s.newRows, filter.Offset, filter.Limit), nil
	}
	if filter.Offset == 0 {
		return pageSearchDocumentRows(s.oldRows, filter.Offset, filter.Limit), nil
	}
	return pageSearchDocumentRows(s.newRows, filter.Offset, filter.Limit), nil
}

func pageSearchDocumentRows(
	rows []search.EshuSearchDocumentRow,
	offset int,
	limit int,
) []search.EshuSearchDocumentRow {
	if offset >= len(rows) {
		return nil
	}
	end := offset + limit
	if end > len(rows) {
		end = len(rows)
	}
	return append([]search.EshuSearchDocumentRow(nil), rows[offset:end]...)
}

type recordingVectorMetadataStore struct {
	rows    []search.EshuSearchVectorMetadata
	batches [][]search.EshuSearchVectorMetadata
}

func (s *recordingVectorMetadataStore) UpsertBatch(_ context.Context, rows []search.EshuSearchVectorMetadata) error {
	s.batches = append(s.batches, rows)
	s.rows = append(s.rows, rows...)
	return nil
}

type recordingVectorValueStore struct {
	rows    []search.EshuSearchVectorValue
	batches [][]search.EshuSearchVectorValue
}

func (s *recordingVectorValueStore) UpsertBatch(_ context.Context, rows []search.EshuSearchVectorValue) error {
	s.batches = append(s.batches, rows)
	s.rows = append(s.rows, rows...)
	return nil
}

type recordingEmbedder struct {
	dims    int
	err     error
	vectors map[string][]float64
	calls   []string
}

func (e *recordingEmbedder) Embed(_ context.Context, text string) ([]float64, error) {
	e.calls = append(e.calls, text)
	if e.err != nil {
		return nil, e.err
	}
	return append([]float64(nil), e.vectors[text]...), nil
}

func (e *recordingEmbedder) Dimensions() int {
	return e.dims
}

func searchDocument(id, repoID, title, path string) searchdocs.Document {
	return searchdocs.Document{
		ID:          id,
		RepoID:      repoID,
		SourceKind:  searchdocs.SourceKindCodeEntity,
		Title:       title,
		Path:        path,
		ContextText: "bounded context",
		Labels:      []string{"go", "handler"},
		GraphHandles: []searchdocs.GraphHandle{{
			Kind: "content_entity",
			ID:   id,
		}},
		TruthScope: searchdocs.TruthScope{Level: searchdocs.TruthLevelDerived},
		Freshness:  searchdocs.Freshness{State: searchdocs.FreshnessFresh},
	}
}

func sameVector(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
