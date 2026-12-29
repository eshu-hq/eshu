// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ContainerImageIdentitySupportFactIDPrefix is the namespace prefix on every
// canonical container-image identity support fact_id.
const ContainerImageIdentitySupportFactIDPrefix = "reducer_container_image_identity_support:"

// ListCurrentContainerImageIdentitySupportFactsQuery pages canonical
// container-image identity support facts through the bounded SQL function.
const ListCurrentContainerImageIdentitySupportFactsQuery = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    fact.source_uri,
    fact.source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM container_image_identity_current_support_facts_for(
    $1::text[],
    $2::text[],
    $3::text[],
    $4::text[],
    $5::text[],
    $6::text,
    $7::integer
) AS fact
`

// ContainerImageIdentitySupportFactFilter bounds current container-image
// identity support reads to matching digests, image refs, repositories, or
// scopes.
type ContainerImageIdentitySupportFactFilter struct {
	// Digests selects support facts matching these image digests.
	Digests []string
	// ImageRefs selects support facts matching these image references.
	ImageRefs []string
	// RepositoryIDs selects support facts matching these owning repository IDs.
	RepositoryIDs []string
	// SourceRepositoryIDs selects support facts matching these source repository IDs.
	SourceRepositoryIDs []string
	// ScopeIDs selects support facts matching these scope IDs.
	ScopeIDs []string
}

// Normalize trims, deduplicates, and sorts every selector slice in filter.
func (filter *ContainerImageIdentitySupportFactFilter) Normalize() {
	filter.Digests = pgshared.CleanStringFilterValues(filter.Digests)
	filter.ImageRefs = pgshared.CleanStringFilterValues(filter.ImageRefs)
	filter.RepositoryIDs = pgshared.CleanStringFilterValues(filter.RepositoryIDs)
	filter.SourceRepositoryIDs = pgshared.CleanStringFilterValues(filter.SourceRepositoryIDs)
	filter.ScopeIDs = pgshared.CleanStringFilterValues(filter.ScopeIDs)
}

// Empty reports whether all selector slices in filter are empty.
func (filter ContainerImageIdentitySupportFactFilter) Empty() bool {
	return len(filter.Digests) == 0 && len(filter.ImageRefs) == 0 &&
		len(filter.RepositoryIDs) == 0 && len(filter.SourceRepositoryIDs) == 0 &&
		len(filter.ScopeIDs) == 0
}

// ContainerImageIdentitySupportCursor holds the decoded byte components of a
// support fact_id for strict lexicographic advancement checks.
type ContainerImageIdentitySupportCursor struct {
	scopeID   []byte
	digest    []byte
	supportID []byte
}

// ParseContainerImageIdentitySupportCursor parses a support fact_id into its
// validated (scopeID, digest, supportID) cursor tuple.
func ParseContainerImageIdentitySupportCursor(factID string) (ContainerImageIdentitySupportCursor, error) {
	if !strings.HasPrefix(factID, ContainerImageIdentitySupportFactIDPrefix) {
		return ContainerImageIdentitySupportCursor{}, fmt.Errorf("missing support namespace")
	}
	parts := strings.Split(factID, ":")
	if len(parts) != 4 {
		return ContainerImageIdentitySupportCursor{}, fmt.Errorf("support cursor has %d parts, want 4", len(parts))
	}
	scopeID, err := hex.DecodeString(parts[1])
	if err != nil || len(scopeID) == 0 || !utf8.Valid(scopeID) {
		return ContainerImageIdentitySupportCursor{}, fmt.Errorf("support cursor has invalid scope component")
	}
	digest, err := hex.DecodeString(parts[2])
	if err != nil || len(digest) == 0 || !utf8.Valid(digest) {
		return ContainerImageIdentitySupportCursor{}, fmt.Errorf("support cursor has invalid digest component")
	}
	supportID, err := hex.DecodeString(parts[3])
	if err != nil || len(supportID) != 32 {
		return ContainerImageIdentitySupportCursor{}, fmt.Errorf("support cursor has invalid support component")
	}
	return ContainerImageIdentitySupportCursor{
		scopeID:   scopeID,
		digest:    digest,
		supportID: supportID,
	}, nil
}

// CompareContainerImageIdentitySupportCursors compares two parsed support
// cursors in canonical (scopeID, digest, supportID) byte order.
func CompareContainerImageIdentitySupportCursors(
	left ContainerImageIdentitySupportCursor,
	right ContainerImageIdentitySupportCursor,
) int {
	if compared := bytes.Compare(left.scopeID, right.scopeID); compared != 0 {
		return compared
	}
	if compared := bytes.Compare(left.digest, right.digest); compared != 0 {
		return compared
	}
	return bytes.Compare(left.supportID, right.supportID)
}

// ListActiveCICDRunCorrelationFacts loads active reducer-owned container image
// identity rows for the artifact digests or image refs observed in one CI/CD
// run generation.
func ListActiveCICDRunCorrelationFacts(
	ctx context.Context,
	env Env,
	digests []string,
	imageRefs []string,
) ([]facts.Envelope, error) {
	return ListCurrentContainerImageIdentitySupportFacts(ctx, env, ContainerImageIdentitySupportFactFilter{
		Digests:   digests,
		ImageRefs: imageRefs,
	})
}

// ListCurrentContainerImageIdentitySupportFacts loads current support facts
// inside one read-only repeatable-read snapshot.
func ListCurrentContainerImageIdentitySupportFacts(
	ctx context.Context,
	env Env,
	filter ContainerImageIdentitySupportFactFilter,
) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	filter.Normalize()
	if filter.Empty() {
		return nil, nil
	}
	var loaded []facts.Envelope
	err := pgshared.WithReadOnlyRepeatableRead(ctx, env.DB, func(queryer db.Queryer) error {
		var loadErr error
		loaded, loadErr = ListCurrentContainerImageIdentitySupportFactsFrom(ctx, queryer, filter)
		return loadErr
	})
	if err != nil {
		return nil, err
	}
	return loaded, nil
}

// ListCurrentContainerImageIdentitySupportFactsFrom pages current support
// facts on an existing queryer and enforces strict cursor advancement.
func ListCurrentContainerImageIdentitySupportFactsFrom(
	ctx context.Context,
	queryer db.Queryer,
	filter ContainerImageIdentitySupportFactFilter,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorFactID string
	var priorCursor *ContainerImageIdentitySupportCursor
	for {
		page, err := listCurrentContainerImageIdentitySupportFactsPage(ctx, queryer, filter, cursorFactID)
		if err != nil {
			return nil, err
		}
		for _, envelope := range page {
			cursor, parseErr := ParseContainerImageIdentitySupportCursor(envelope.FactID)
			if parseErr != nil {
				return nil, fmt.Errorf("list current container image identity supports: invalid fact ID %q: %w", envelope.FactID, parseErr)
			}
			if priorCursor != nil && CompareContainerImageIdentitySupportCursors(*priorCursor, cursor) >= 0 {
				return nil, fmt.Errorf("list current container image identity supports: cursor did not advance after %q", cursorFactID)
			}
			priorCursor = &cursor
		}
		loaded = append(loaded, page...)
		if len(page) < pgshared.ListFactsByKindPageSize {
			return loaded, nil
		}
		cursorFactID = page[len(page)-1].FactID
	}
}

func listCurrentContainerImageIdentitySupportFactsPage(
	ctx context.Context,
	queryer db.Queryer,
	filter ContainerImageIdentitySupportFactFilter,
	cursorFactID string,
) ([]facts.Envelope, error) {
	rows, err := queryer.QueryContext(
		ctx,
		ListCurrentContainerImageIdentitySupportFactsQuery,
		filter.Digests,
		filter.ImageRefs,
		filter.RepositoryIDs,
		filter.SourceRepositoryIDs,
		filter.ScopeIDs,
		cursorFactID,
		pgshared.ListFactsByKindPageSize,
	)
	if err != nil {
		return nil, fmt.Errorf("list current container image identity supports: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list current container image identity supports: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list current container image identity supports: %w", err)
	}
	return loaded, nil
}

// CombineDistinctFactStreams merges fact streams while failing closed on empty
// or duplicate fact IDs.
func CombineDistinctFactStreams(streams ...[]facts.Envelope) ([]facts.Envelope, error) {
	total := 0
	for _, stream := range streams {
		total += len(stream)
	}
	combined := make([]facts.Envelope, 0, total)
	seen := make(map[string]struct{}, total)
	for _, stream := range streams {
		for _, envelope := range stream {
			if envelope.FactID == "" {
				return nil, fmt.Errorf("combine fact streams: empty fact ID")
			}
			if _, duplicate := seen[envelope.FactID]; duplicate {
				return nil, fmt.Errorf("combine fact streams: duplicate fact ID %q", envelope.FactID)
			}
			seen[envelope.FactID] = struct{}{}
			combined = append(combined, envelope)
		}
	}
	return combined, nil
}
