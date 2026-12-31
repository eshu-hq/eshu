// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recovery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type liveBootstrapTestRows struct {
	schema string
	read   bool
}

func (r *liveBootstrapTestRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *liveBootstrapTestRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("unexpected scan arity %d", len(dest))
	}
	p, ok := dest[0].(*string)
	if !ok {
		return fmt.Errorf("unexpected scan dest %T", dest[0])
	}
	*p = r.schema
	return nil
}

func (r *liveBootstrapTestRows) Err() error   { return nil }
func (r *liveBootstrapTestRows) Close() error { return nil }

type liveBootstrapTestExec struct {
	schema   string
	queryErr error
	queries  []string
	executed []string
}

func (e *liveBootstrapTestExec) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	e.queries = append(e.queries, query)
	if e.queryErr != nil {
		return nil, e.queryErr
	}
	return &liveBootstrapTestRows{schema: e.schema}, nil
}

func (e *liveBootstrapTestExec) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	e.executed = append(e.executed, query)
	return nil, nil
}

func TestApplyLiveBootstrapPublicOnlySelection(t *testing.T) {
	t.Parallel()

	defs := migrations.BootstrapDefinitions()
	var baselineSQL, publicOnlySQL string
	nonPublicCount := 0
	for _, def := range defs {
		switch def.Path {
		case migrations.BaselinePath:
			baselineSQL = def.SQL
		case migrations.BaselinePublicOnlyPath:
			if !def.PublicOnly {
				t.Fatalf("expected %s to have PublicOnly=true", def.Path)
			}
			publicOnlySQL = def.SQL
		}
		if !def.PublicOnly {
			nonPublicCount++
		}
	}
	if baselineSQL == "" || publicOnlySQL == "" {
		t.Fatalf("expected both %s and %s in BootstrapDefinitions", migrations.BaselinePath, migrations.BaselinePublicOnlyPath)
	}

	t.Run("public_schema_applies_public_only_definitions", func(t *testing.T) {
		t.Parallel()
		exec := &liveBootstrapTestExec{schema: "public"}
		if err := applyLiveBootstrapWith(context.Background(), exec); err != nil {
			t.Fatalf("applyLiveBootstrapWith(public): %v", err)
		}
		if len(exec.queries) != 1 || exec.queries[0] != `SELECT current_schema()` {
			t.Fatalf("queries = %v, want [SELECT current_schema()]", exec.queries)
		}
		if len(exec.executed) != len(defs) {
			t.Fatalf("executed %d definitions, want %d (including public-only)", len(exec.executed), len(defs))
		}
		if !slices.Contains(exec.executed, baselineSQL) {
			t.Fatalf("missing %s SQL in public bootstrap", migrations.BaselinePath)
		}
		if !slices.Contains(exec.executed, publicOnlySQL) {
			t.Fatalf("missing %s SQL in public bootstrap", migrations.BaselinePublicOnlyPath)
		}
	})

	t.Run("isolated_schema_skips_public_only_definitions", func(t *testing.T) {
		t.Parallel()
		exec := &liveBootstrapTestExec{schema: "isolated_test_schema"}
		if err := applyLiveBootstrapWith(context.Background(), exec); err != nil {
			t.Fatalf("applyLiveBootstrapWith(isolated): %v", err)
		}
		if len(exec.queries) != 1 || exec.queries[0] != `SELECT current_schema()` {
			t.Fatalf("queries = %v, want [SELECT current_schema()]", exec.queries)
		}
		if len(exec.executed) != nonPublicCount {
			t.Fatalf("executed %d definitions, want %d (excluding public-only)", len(exec.executed), nonPublicCount)
		}
		if !slices.Contains(exec.executed, baselineSQL) {
			t.Fatalf("missing %s SQL in isolated bootstrap", migrations.BaselinePath)
		}
		if slices.Contains(exec.executed, publicOnlySQL) {
			t.Fatalf("unexpected %s SQL in isolated bootstrap", migrations.BaselinePublicOnlyPath)
		}
	})

	t.Run("schema_query_error_aborts_before_exec", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("schema probe failed")
		exec := &liveBootstrapTestExec{queryErr: wantErr}
		err := applyLiveBootstrapWith(context.Background(), exec)
		if !errors.Is(err, wantErr) {
			t.Fatalf("applyLiveBootstrapWith(error) = %v, want %v", err, wantErr)
		}
		if len(exec.executed) != 0 {
			t.Fatalf("executed %d statements after schema probe failure, want 0", len(exec.executed))
		}
	})
}

func TestExecBaselineWithInstallsPgTrgmInPublicBeforeBaseline(t *testing.T) {
	t.Parallel()

	exec := &liveBootstrapTestExec{schema: "liveness_proof_pool_1"}
	if err := execBaselineWith(context.Background(), exec); err != nil {
		t.Fatalf("execBaselineWith: %v", err)
	}
	const wantTrgm = "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"
	if len(exec.executed) < 3 {
		t.Fatalf("executed %d statements, want search_path + pg_trgm + baseline", len(exec.executed))
	}
	if exec.executed[0] != "SET search_path TO liveness_proof_pool_1, public" {
		t.Fatalf("stmt[0] = %q, want widened search_path", exec.executed[0])
	}
	if exec.executed[1] != wantTrgm {
		t.Fatalf("stmt[1] = %q, want %q", exec.executed[1], wantTrgm)
	}
}

func TestOpenLivenessProofDBDoesNotRequireDisposableOptIn(t *testing.T) {
	t.Setenv("ESHU_POSTGRES_DISPOSABLE", "")
	t.Setenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN", "")
	t.Setenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE", "")
	dsn := "postgres://eshu:change-me@127.0.0.1:1/eshu_liveness_hermetic?sslmode=disable"
	t.Setenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN", dsn)

	database := openLivenessProofDB(t, dsn)
	if database == nil {
		t.Fatal("openLivenessProofDB returned nil")
	}
	if got := database.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", got)
	}
}

func fenceCounterMetrics(failureClass string) metricdata.ResourceMetrics {
	return metricdata.ResourceMetrics{
		ScopeMetrics: []metricdata.ScopeMetrics{{
			Metrics: []metricdata.Metrics{{
				Name: "eshu_dp_superseded_generation_fence_total",
				Data: metricdata.Sum[int64]{
					Temporality: metricdata.CumulativeTemporality,
					IsMonotonic: true,
					DataPoints: []metricdata.DataPoint[int64]{{
						Attributes: attribute.NewSet(attribute.String("failure_class", failureClass)),
						Value:      1,
					}},
				},
			}},
		}},
	}
}

func TestAssertCounterPresentWithLabelsAcceptsMatchingLabel(t *testing.T) {
	assertCounterPresentWithLabels(
		t,
		fenceCounterMetrics(failure.ReplayGenerationSupersededClass),
		"eshu_dp_superseded_generation_fence_total",
		map[string]string{"failure_class": failure.ReplayGenerationSupersededClass},
	)
}

func TestAssertCounterPresentWithLabelsRejectsMismatchedLabel(t *testing.T) {
	if os.Getenv("ESHU_RECOVERY_COUNTER_LABEL_CHILD") == "1" {
		assertCounterPresentWithLabels(
			t,
			fenceCounterMetrics("other_failure_class"),
			"eshu_dp_superseded_generation_fence_total",
			map[string]string{"failure_class": failure.ReplayGenerationSupersededClass},
		)
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestAssertCounterPresentWithLabelsRejectsMismatchedLabel$", "-test.count=1")
	cmd.Env = append(os.Environ(), "ESHU_RECOVERY_COUNTER_LABEL_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("mismatched failure_class succeeded:\n%s", out)
	}
	if !strings.Contains(string(out), "missing labels") {
		t.Fatalf("mismatched failure_class failed without label assertion:\n%s", out)
	}
}
