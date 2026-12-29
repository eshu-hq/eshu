// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// FileContentRow represents a single file content row returned by reads and searches.
type FileContentRow struct {
	RepoID          string
	RelativePath    string
	CommitSHA       string
	Content         string
	ContentHash     string
	LineCount       int
	Language        string
	ArtifactType    string
	TemplateDialect string
	IACRelevant     *bool
}

// EntityContentRow represents a single entity content row returned by reads and searches.
type EntityContentRow struct {
	EntityID        string
	RepoID          string
	RelativePath    string
	EntityType      string
	EntityName      string
	StartLine       int
	EndLine         int
	StartByte       *int
	EndByte         *int
	Language        string
	ArtifactType    string
	TemplateDialect string
	IACRelevant     *bool
	SourceCache     string
}

// ContentStore provides batch-write access to the Postgres content store.
type ContentStore struct {
	database db.ExecQueryer
	Now      func() time.Time
}

func (s ContentStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}
