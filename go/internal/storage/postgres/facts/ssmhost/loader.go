// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// DefaultPageSize caps each keyset-paginated Postgres batch of active-generation
// SSM host fact envelopes when reading within one repeatable-read snapshot.
const DefaultPageSize = 500

// Loader queries active-generation aws_ssm_host_application and
// aws_ssm_host_platform fact envelopes from Postgres.
type Loader struct {
	queryer  db.Queryer
	pageSize int
}

// NewLoader constructs a Loader over queryer (commonly *sql.DB, a db.Queryer,
// or a Postgres FactStore read handle supporting repeatable-read snapshots).
func NewLoader(queryer db.Queryer) (*Loader, error) {
	if queryer == nil {
		return nil, fmt.Errorf("ssmhost: nil queryer")
	}
	return &Loader{
		queryer:  queryer,
		pageSize: DefaultPageSize,
	}, nil
}

// ListSSMHostFactEnvelopes loads active-generation aws_ssm_host_application and
// aws_ssm_host_platform fact envelopes for instanceIDs. Empty selectors fail
// closed with (nil, false, nil) and execute zero queries.
func (l *Loader) ListSSMHostFactEnvelopes(
	ctx context.Context,
	instanceIDs []string,
	limit int,
) ([]facts.Envelope, bool, error) {
	if limit < 0 {
		return nil, false, fmt.Errorf("ssmhost: negative limit %d", limit)
	}
	cleanIDs := cleanNonEmpty(instanceIDs, false)
	if len(cleanIDs) == 0 {
		return nil, false, nil
	}
	return l.ListActiveHostFactEnvelopes(ctx, Filter{
		InstanceIDs: cleanIDs,
		Limit:       limit,
	})
}

// ListSSMHostApplicationFactEnvelopes loads active-generation
// aws_ssm_host_application fact envelopes matching any non-empty packageID or
// application name. When both are empty, it fails closed with (nil, false, nil).
func (l *Loader) ListSSMHostApplicationFactEnvelopes(
	ctx context.Context,
	packageIDs []string,
	names []string,
	limit int,
) ([]facts.Envelope, bool, error) {
	return l.ListActiveApplicationFactEnvelopes(ctx, PackageFilter{
		PackageIDs: packageIDs,
		Names:      names,
		Limit:      limit,
	})
}

// ListActiveSSMHostEnvelopesByHosts loads active-generation application and
// platform envelopes for the specified SSM host tuples. Tuples without an
// InstanceID are ignored; an empty host set fails closed with (nil, false, nil).
func (l *Loader) ListActiveSSMHostEnvelopesByHosts(
	ctx context.Context,
	hosts []cloud.SSMHostTuple,
	limit int,
) ([]facts.Envelope, bool, error) {
	if limit < 0 {
		return nil, false, fmt.Errorf("ssmhost: negative limit %d", limit)
	}
	normalized := normalizeHosts(hosts)
	if len(normalized) == 0 {
		return nil, false, nil
	}
	return l.ListActiveHostFactEnvelopes(ctx, Filter{
		Hosts: normalized,
		Limit: limit,
	})
}

// ListActiveHostFactEnvelopes executes a filtered active-generation read of
// aws_ssm_host_application and/or aws_ssm_host_platform fact envelopes.
func (l *Loader) ListActiveHostFactEnvelopes(
	ctx context.Context,
	filter Filter,
) ([]facts.Envelope, bool, error) {
	if l == nil || l.queryer == nil {
		return nil, false, fmt.Errorf("ssmhost: uninitialized loader")
	}
	if filter.Limit < 0 {
		return nil, false, fmt.Errorf("ssmhost: negative limit %d", filter.Limit)
	}
	normalized, err := normalizeFilter(filter)
	if err != nil {
		return nil, false, err
	}
	if !normalized.AllowAll &&
		len(normalized.InstanceIDs) == 0 &&
		len(normalized.Hosts) == 0 &&
		len(normalized.ScopeIDs) == 0 {
		return nil, false, fmt.Errorf("ssmhost: Filter requires at least one selector or AllowAll")
	}

	return l.runPagedQuery(ctx, normalized.Limit, func(cursor string, pageLimit int) (string, []any, error) {
		return BuildActiveHostFactsSQL(normalized, cursor, pageLimit)
	})
}

// ListActiveApplicationFactEnvelopes executes a filtered active-generation
// read of aws_ssm_host_application fact envelopes matching package criteria.
// When neither PackageIDs nor Names has a non-empty entry, it fails closed with
// (nil, false, nil) and zero DB queries.
func (l *Loader) ListActiveApplicationFactEnvelopes(
	ctx context.Context,
	filter PackageFilter,
) ([]facts.Envelope, bool, error) {
	if l == nil || l.queryer == nil {
		return nil, false, fmt.Errorf("ssmhost: uninitialized loader")
	}
	if filter.Limit < 0 {
		return nil, false, fmt.Errorf("ssmhost: negative limit %d", filter.Limit)
	}
	normalized := normalizePackageFilter(filter)
	if len(normalized.PackageIDs) == 0 && len(normalized.Names) == 0 && len(normalized.NamePrefixes) == 0 {
		return nil, false, nil
	}
	return l.runPagedQuery(ctx, normalized.Limit, func(cursor string, pageLimit int) (string, []any, error) {
		return BuildActiveApplicationFactsSQL(normalized, cursor, pageLimit)
	})
}

func (l *Loader) runPagedQuery(
	ctx context.Context,
	limit int,
	buildPage func(cursor string, pageLimit int) (string, []any, error),
) ([]facts.Envelope, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch beginner := l.queryer.(type) {
	case db.ReadOnlyRepeatableReadBeginner:
		tx, err := beginner.BeginReadOnlyRepeatableRead(ctx)
		if err != nil {
			return nil, false, fmt.Errorf("ssmhost: begin repeatable-read snapshot: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		envs, truncated, err := fetchAllPages(ctx, tx, l.effectivePageSize(), limit, buildPage)
		if err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, fmt.Errorf("ssmhost: commit repeatable-read snapshot: %w", err)
		}
		return envs, truncated, nil
	case db.ReadSnapshotBeginner:
		tx, err := beginner.BeginReadOnlySnapshot(ctx)
		if err != nil {
			return nil, false, fmt.Errorf("ssmhost: begin read-only snapshot: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		envs, truncated, err := fetchAllPages(ctx, tx, l.effectivePageSize(), limit, buildPage)
		if err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, fmt.Errorf("ssmhost: commit read-only snapshot: %w", err)
		}
		return envs, truncated, nil
	default:
		return fetchAllPages(ctx, l.queryer, l.effectivePageSize(), limit, buildPage)
	}
}

func (l *Loader) effectivePageSize() int {
	if l.pageSize > 0 {
		return l.pageSize
	}
	return DefaultPageSize
}

func fetchAllPages(
	ctx context.Context,
	q db.Queryer,
	pageSize int,
	limit int,
	buildPage func(cursor string, pageLimit int) (string, []any, error),
) ([]facts.Envelope, bool, error) {
	var out []facts.Envelope
	cursor := ""
	for {
		fetchLimit := pageSize
		if limit > 0 {
			remaining := limit - len(out)
			switch {
			case remaining <= 0:
				// Peek one additional row past an exact page boundary to determine truncation accurately.
				fetchLimit = 1
			case remaining+1 < fetchLimit:
				fetchLimit = remaining + 1
			}
		}

		query, args, err := buildPage(cursor, fetchLimit)
		if err != nil {
			return nil, false, err
		}
		page, err := queryPage(ctx, q, query, args)
		if err != nil {
			return nil, false, err
		}
		if limit > 0 && len(out)+len(page) > limit {
			need := limit - len(out)
			out = append(out, page[:need]...)
			return out, true, nil
		}
		out = append(out, page...)
		if len(page) < fetchLimit {
			return out, false, nil
		}
		lastID := page[len(page)-1].FactID
		if lastID == cursor {
			return nil, false, fmt.Errorf("ssmhost: cursor %q did not advance", cursor)
		}
		cursor = lastID
	}
}

func queryPage(ctx context.Context, q db.Queryer, query string, args []any) ([]facts.Envelope, error) {
	execArgs := make([]any, 0, len(args)+1)
	execArgs = append(execArgs, pgx.QueryExecModeCacheDescribe)
	execArgs = append(execArgs, args...)
	rows, err := q.QueryContext(ctx, query, execArgs...)
	if err != nil {
		return nil, fmt.Errorf("ssmhost: query active SSM host facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var page []facts.Envelope
	for rows.Next() {
		env, err := scanFactEnvelope(rows)
		if err != nil {
			return nil, err
		}
		page = append(page, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ssmhost: iterate active SSM host facts: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("ssmhost: close active SSM host fact rows: %w", err)
	}
	return page, nil
}

func scanFactEnvelope(rows db.Rows) (facts.Envelope, error) {
	var env facts.Envelope
	var rawPayload []byte
	if err := rows.Scan(
		&env.FactID,
		&env.ScopeID,
		&env.GenerationID,
		&env.FactKind,
		&env.StableFactKey,
		&env.SchemaVersion,
		&env.CollectorKind,
		&env.FencingToken,
		&env.SourceConfidence,
		&env.SourceRef.SourceSystem,
		&env.SourceRef.FactKey,
		&env.SourceRef.SourceURI,
		&env.SourceRef.SourceRecordID,
		&env.ObservedAt,
		&env.IsTombstone,
		&rawPayload,
	); err != nil {
		return facts.Envelope{}, fmt.Errorf("ssmhost: scan fact envelope: %w", err)
	}
	env.SourceRef.ScopeID = env.ScopeID
	env.SourceRef.GenerationID = env.GenerationID
	payload, err := payloadstore.UnmarshalPayload(rawPayload)
	if err != nil {
		return facts.Envelope{}, fmt.Errorf("ssmhost: unmarshal fact %s payload: %w", env.FactID, err)
	}
	env.Payload = payload
	return env, nil
}
