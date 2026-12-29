// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	semanticstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/semantic"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
)

// This file keeps the fake query harness the leaf package tests script
// store reads through. The root package carries its own copy for its
// tests; both route by the same shipped query constants.

type fakeQueryer struct {
	responses []fakeRows
	queries   []string
	// args records each call's bind arguments so a test can prove the store
	// actually passes a value through to the query, not merely that a caller
	// set a struct field (#5167 review).
	args [][]any
}

func (q *fakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	// The source-pacing status reads (#10882) are additive snapshot
	// sections scripted by their own tests through a dedicated fake; here
	// they must never consume another test's scripted response queue.
	if query == pgshared.SourceClaimableSignalQuery || query == pgshared.SourceBackpressureLatchQuery {
		return &fakeRows{}, nil
	}
	if len(q.responses) == 0 {
		if isWorkflowCoordinatorStatusQuery(query) {
			return &fakeRows{}, nil
		}
		if isInfraInventoryStatusQuery(query) {
			return &fakeRows{rows: [][]any{{int64(0), float64(0)}}}, nil
		}
		if query == vulnerabilitystore.VulnerabilitySourceStatusQuery {
			return &fakeRows{}, nil
		}
		if query == CollectorFactEvidenceQuery {
			return &fakeRows{}, nil
		}
		if query == CollectorGenerationDeadLetterStatusQuery {
			return &fakeRows{rows: [][]any{{int64(0), int64(0), int64(0), 0.0}}}, nil
		}
		if query == ProducerActivityQuery {
			return &fakeRows{rows: [][]any{{false, nil}}}, nil
		}
		if query == semanticstore.SemanticExtractionObservabilityQuery {
			return &fakeRows{}, nil
		}
		if strings.Contains(query, "FROM repository_selection_observations") {
			return &fakeRows{}, nil
		}
		return nil, fmt.Errorf("unexpected query: %s", query)
	}

	rows := q.responses[0]
	q.responses = q.responses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	return &rows, nil
}

type fakeRows struct {
	rows  [][]any
	err   error
	index int
}

func (r *fakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *int:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64 for int target", i, row[i])
			}
			*target = int(value)
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want float64", i, row[i])
			}
			*target = value
		case *sql.NullString:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullString{}
			case string:
				*target = sql.NullString{String: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want string or nil", i, row[i])
			}
		case *sql.NullFloat64:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullFloat64{}
			case float64:
				*target = sql.NullFloat64{Float64: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want float64 or nil", i, row[i])
			}
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		case *sql.NullTime:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullTime{}
			case time.Time:
				*target = sql.NullTime{Time: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want time.Time or nil", i, row[i])
			}
		case *array.StringArray:
			switch value := row[i].(type) {
			case nil:
				*target = array.StringArray{}
			case []string:
				*target = array.StringArray(value)
			case array.StringArray:
				*target = value
			default:
				return fmt.Errorf("row[%d] type = %T, want string array", i, row[i])
			}
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *fakeRows) Err() error { return nil }

func (r *fakeRows) Close() error { return nil }

// isInfraInventoryStatusQuery matches the infra read model fence-state read
// (inventory.ReadFenceState) that the status snapshot issues.
func isInfraInventoryStatusQuery(query string) bool {
	return strings.Contains(query, "FROM infra_resource_entity_dirty_repos")
}

func isWorkflowCoordinatorStatusQuery(query string) bool {
	return strings.Contains(query, "FROM collector_instances") ||
		strings.Contains(query, "FROM workflow_runs") ||
		strings.Contains(query, "FROM workflow_work_items") ||
		strings.Contains(query, "JOIN workflow_work_items") ||
		strings.Contains(query, "FROM workflow_run_completeness") ||
		strings.Contains(query, "FROM workflow_claims") ||
		strings.Contains(query, "FROM aws_scan_status") ||
		strings.Contains(query, "FROM collector_generation_dead_letters") ||
		isTerraformStateAdminQuery(query)
}

// isTerraformStateAdminQuery flags the optional tfstate admin status queries
// so existing fake queryers in this package can return empty rows for runtimes
// whose fixtures do not exercise tfstate evidence.
func isTerraformStateAdminQuery(query string) bool {
	return strings.Contains(query, "FROM ranked_generations") ||
		strings.Contains(query, "FROM warning_rows")
}
