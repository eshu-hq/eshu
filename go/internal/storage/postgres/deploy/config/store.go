// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// DefaultLimit bounds unspecified page sizes for deployment config reads.
	DefaultLimit = 50
	// MaxLimit caps maximum items returned per page.
	MaxLimit = 200
)

// ConfigKinds lists the indexed metadata config_kind values on content_entities.
var ConfigKinds = []string{
	"datasource",
	"jndi_resource",
	"servlet_declaration",
	"secret_reference",
}

// Cursor identifies the deterministic keyset position on content_entities.
type Cursor struct {
	RepoID       string `json:"repo_id"`
	RelativePath string `json:"relative_path"`
	StartLine    int    `json:"start_line"`
	EntityID     string `json:"entity_id"`
}

// Filter specifies bounded predicates and keyset pagination for deployment
// configuration reads. When AllowAllRepos is false and RepoIDs is empty, List
// returns an empty page without querying Postgres.
type Filter struct {
	RepoIDs       []string
	AllowAllRepos bool
	ConfigKind    string
	Provider      string
	JNDIName      string
	Host          string
	Limit         int
	After         *Cursor
}

// Item represents one metadata-only deployment config entity from
// content_entities with SourceCache unconditionally withheld.
type Item struct {
	EntityID     string         `json:"entity_id"`
	RepoID       string         `json:"repo_id"`
	RelativePath string         `json:"relative_path"`
	EntityType   string         `json:"entity_type"`
	EntityName   string         `json:"entity_name"`
	StartLine    int            `json:"start_line"`
	EndLine      int            `json:"end_line"`
	Language     string         `json:"language"`
	SourceCache  string         `json:"source_cache"`
	ConfigKind   string         `json:"config_kind"`
	Metadata     map[string]any `json:"metadata"`
}

// Page holds one keyset page of deployment config entities.
type Page struct {
	Items      []Item  `json:"items"`
	Truncated  bool    `json:"truncated"`
	NextCursor *Cursor `json:"next_cursor,omitempty"`
}

// Store queries content_entities for deployment configuration metadata.
type Store struct {
	db db.ReadStore
}

// NewStore builds a Store over readStore.
func NewStore(readStore db.ReadStore) *Store {
	return &Store{db: readStore}
}

var forbiddenMetadataKeys = map[string]struct{}{
	"password":     {},
	"passwd":       {},
	"pwd":          {},
	"secret":       {},
	"token":        {},
	"credential":   {},
	"private_key":  {},
	"source":       {},
	"source_cache": {},
	"content_body": {},
}

// List reads one bounded, deterministically ordered page of deployment config
// entities from content_entities.
func (s *Store) List(ctx context.Context, filter Filter) (Page, error) {
	if s == nil || s.db == nil {
		return Page{}, errors.New("postgres read store is required")
	}

	if !filter.AllowAllRepos && len(filter.RepoIDs) == 0 {
		return Page{Items: []Item{}}, nil
	}

	limit := NormalizeLimit(filter.Limit)
	query, args := buildListQuery(filter, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return Page{}, fmt.Errorf("list deployment config entities: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Item, 0, limit+1)
	for rows.Next() {
		var (
			item           Item
			rawSourceCache string
			rawMeta        []byte
		)
		if err := rows.Scan(
			&item.EntityID,
			&item.RepoID,
			&item.RelativePath,
			&item.EntityType,
			&item.EntityName,
			&item.StartLine,
			&item.EndLine,
			&item.Language,
			&rawSourceCache,
			&rawMeta,
		); err != nil {
			return Page{}, fmt.Errorf("scan deployment config entity: %w", err)
		}
		_ = rawSourceCache
		// Always clear SourceCache in Go in addition to selecting '' AS source_cache.
		item.SourceCache = ""
		meta, err := decodeSafeMetadata(rawMeta)
		if err != nil {
			return Page{}, fmt.Errorf("decode deployment config metadata for %s: %w", item.EntityID, err)
		}
		item.Metadata = meta
		if ck, ok := item.Metadata["config_kind"].(string); ok {
			item.ConfigKind = ck
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("iterate deployment config entities: %w", err)
	}

	var truncated bool
	var next *Cursor
	if len(items) > limit {
		truncated = true
		items = items[:limit]
		last := items[len(items)-1]
		next = &Cursor{
			RepoID:       last.RepoID,
			RelativePath: last.RelativePath,
			StartLine:    last.StartLine,
			EntityID:     last.EntityID,
		}
	}
	return Page{
		Items:      items,
		Truncated:  truncated,
		NextCursor: next,
	}, nil
}

// NormalizeLimit clamps requested limits into [1, MaxLimit], defaulting to DefaultLimit.
func NormalizeLimit(limit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > MaxLimit {
		return MaxLimit
	}
	return limit
}

func buildListQuery(filter Filter, limit int) (string, []any) {
	var b strings.Builder
	args := make([]any, 0, 8)
	nextArg := func(val any) string {
		args = append(args, val)
		return "$" + strconv.Itoa(len(args))
	}

	b.WriteString(`SELECT
    entity_id,
    repo_id,
    relative_path,
    entity_type,
    entity_name,
    start_line,
    end_line,
    language,
    '' AS source_cache,
    COALESCE(metadata, '{}'::jsonb) AS metadata
FROM content_entities
WHERE entity_type = 'Variable'
  AND metadata->>'config_kind' IN ('datasource', 'jndi_resource', 'servlet_declaration', 'secret_reference')`)

	if !filter.AllowAllRepos {
		if len(filter.RepoIDs) == 1 {
			b.WriteString("\n  AND repo_id = ")
			b.WriteString(nextArg(filter.RepoIDs[0]))
		} else {
			b.WriteString("\n  AND repo_id = ANY(")
			b.WriteString(nextArg(filter.RepoIDs))
			b.WriteString("::text[])")
		}
	}
	if filter.ConfigKind != "" {
		b.WriteString("\n  AND metadata->>'config_kind' = ")
		b.WriteString(nextArg(filter.ConfigKind))
	}
	if filter.Provider != "" {
		b.WriteString("\n  AND metadata->>'provider' = ")
		b.WriteString(nextArg(filter.Provider))
	}
	if filter.JNDIName != "" {
		b.WriteString("\n  AND metadata->>'jndi_name' = ")
		b.WriteString(nextArg(filter.JNDIName))
	}
	if filter.Host != "" {
		b.WriteString("\n  AND metadata->>'host' = ")
		b.WriteString(nextArg(filter.Host))
	}
	if filter.After != nil {
		b.WriteString("\n  AND (repo_id, relative_path, start_line, entity_id) > (")
		b.WriteString(nextArg(filter.After.RepoID))
		b.WriteString(", ")
		b.WriteString(nextArg(filter.After.RelativePath))
		b.WriteString(", ")
		b.WriteString(nextArg(filter.After.StartLine))
		b.WriteString(", ")
		b.WriteString(nextArg(filter.After.EntityID))
		b.WriteString(")")
	}

	b.WriteString("\nORDER BY repo_id ASC, relative_path ASC, start_line ASC, entity_id ASC\nLIMIT ")
	b.WriteString(nextArg(limit + 1))

	return b.String(), args
}

func decodeSafeMetadata(raw []byte) (map[string]any, error) {
	out := make(map[string]any)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("unmarshal metadata json: %w", err)
		}
	}
	for k := range out {
		if _, blocked := forbiddenMetadataKeys[strings.ToLower(k)]; blocked {
			delete(out, k)
		}
	}
	out["source_cache_withheld"] = true
	return out, nil
}
