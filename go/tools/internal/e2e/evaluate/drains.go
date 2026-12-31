// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // pgx stdlib driver for database/sql

	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

// drainCountsSQL reads all queue drain indicators in one MVCC snapshot so
// producer completions cannot vanish between separate ledger queries.
const drainCountsSQL = `
SELECT
    (SELECT count(*) FROM fact_work_items
     WHERE status NOT IN ('succeeded', 'superseded')),
    (SELECT count(*) FROM fact_work_items
     WHERE status = 'dead_letter'),
    (SELECT count(*) FROM shared_projection_intents
     WHERE completed_at IS NULL),
    (SELECT count(*) FROM shared_projection_intents
     WHERE completed_at IS NULL
       AND NOT (projection_domain = ANY(string_to_array($1, ',')))),
    (SELECT count(*) FROM shared_projection_intents
     WHERE completed_at IS NULL
       AND projection_domain = ANY(string_to_array($1, ','))),
    (SELECT count(*) FROM shared_projection_intents
     WHERE completed_at IS NULL AND projection_domain = 'repo_dependency'
       AND NOT (projection_domain = ANY(string_to_array($1, ',')))),
    (SELECT count(DISTINCT projection_domain) FROM shared_projection_intents
     WHERE projection_domain = ANY(string_to_array($2, ','))),
    (SELECT count(*) FROM cross_scope_completion_events
     WHERE status IN ('pending', 'claimed', 'running', 'retrying')),
    (SELECT count(*) FROM shared_projection_unroutable_intents),
    (SELECT count(*) FROM supply_chain_impact_asset_dirty_triggers)`

const residualBreakdownSQL = `
SELECT domain, status, COALESCE(failure_class, ''), count(*)
FROM fact_work_items
WHERE status NOT IN ('succeeded', 'superseded')
GROUP BY domain, status, COALESCE(failure_class, '')
ORDER BY count(*) DESC, domain, status`

// ResidualRow describes one grouped residual work-item bucket when a drain
// times out or leaves dead letters behind.
type ResidualRow struct {
	Domain       string
	Status       string
	FailureClass string
	Count        int64
}

// DrainQuerier reads queue drain state from Postgres or a unit-test double.
type DrainQuerier interface {
	Counts(ctx context.Context) (gg.DrainCounts, error)
	ResidualBreakdown(ctx context.Context) ([]ResidualRow, error)
}

// SQLDrainQuerier reads atomic drain counts from Postgres.
type SQLDrainQuerier struct {
	db               *sql.DB
	advisoryDomains  string
	populatedDomains string
}

// OpenDrainQuerier opens a Postgres connection for drain polling.
func OpenDrainQuerier(ctx context.Context, dsn, advisoryDomains, populatedDomains string) (*SQLDrainQuerier, func(), error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("evaluate: open postgres for drains: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("evaluate: ping postgres for drains: %w", err)
	}
	return &SQLDrainQuerier{
		db:               db,
		advisoryDomains:  advisoryDomains,
		populatedDomains: populatedDomains,
	}, func() { _ = db.Close() }, nil
}

// Counts reads a single atomic snapshot of queue residuals and populated
// domains.
func (q *SQLDrainQuerier) Counts(ctx context.Context) (gg.DrainCounts, error) {
	var counts gg.DrainCounts
	err := q.db.QueryRowContext(ctx, drainCountsSQL, q.advisoryDomains, q.populatedDomains).Scan(
		&counts.FactWorkItemsResidual,
		&counts.FactWorkItemsDeadLetter,
		&counts.SharedIntentsNonterminal,
		&counts.SharedIntentsRequiredNonterminal,
		&counts.SharedIntentsAdvisoryNonterminal,
		&counts.RepoDependencyNonterminal,
		&counts.PopulatedDomainsPresent,
		&counts.CrossScopeCompletionEventsNonterminal,
		&counts.SharedIntentsUnroutableQuarantined,
		&counts.AssetDirtyTriggersPending,
	)
	if err != nil {
		return gg.DrainCounts{}, fmt.Errorf("evaluate: read drain counts: %w", err)
	}
	return counts, nil
}

// ResidualBreakdown returns nonterminal fact_work_items grouped by domain,
// status, and failure class for actionable failure diagnostics.
func (q *SQLDrainQuerier) ResidualBreakdown(ctx context.Context) ([]ResidualRow, error) {
	rows, err := q.db.QueryContext(ctx, residualBreakdownSQL)
	if err != nil {
		return nil, fmt.Errorf("evaluate: query residual breakdown: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []ResidualRow
	for rows.Next() {
		var row ResidualRow
		if err := rows.Scan(&row.Domain, &row.Status, &row.FailureClass, &row.Count); err != nil {
			return nil, fmt.Errorf("evaluate: scan residual row: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("evaluate: iterate residual rows: %w", err)
	}
	return out, nil
}

// PollUntilDrained polls q until all queues satisfy assertions AND at least
// expectedPopulatedDomains domains have been observed populated (preventing an
// unreduced empty database from passing vacuously). It returns the last
// observed counts, whether convergence succeeded, and any query/context error.
func PollUntilDrained(
	ctx context.Context,
	q DrainQuerier,
	assertions gg.DrainAssertions,
	expectedPopulatedDomains int,
	timeout, pollInterval time.Duration,
	progress io.Writer,
) (gg.DrainCounts, bool, error) {
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	deadline := time.Now().Add(timeout)
	populated := expectedPopulatedDomains <= 0
	start := time.Now()
	lastLog := start

	for {
		counts, err := q.Counts(ctx)
		if err != nil {
			return counts, false, fmt.Errorf("evaluate: poll drain counts: %w", err)
		}
		if counts.PopulatedDomainsPresent >= int64(expectedPopulatedDomains) {
			populated = true
		}
		if populated && counts.Drained(assertions) {
			return counts, true, nil
		}
		if progress != nil && time.Since(lastLog) >= 15*time.Second {
			lastLog = time.Now()
			_, _ = fmt.Fprintf(progress,
				"drains: polling (%s elapsed): fact_residual=%d dead_letter=%d shared_intents=%d completion_events=%d populated_domains=%d/%d\n",
				lastLog.Sub(start).Round(time.Second),
				counts.FactWorkItemsResidual,
				counts.FactWorkItemsDeadLetter,
				counts.SharedIntentsRequiredNonterminal,
				counts.CrossScopeCompletionEventsNonterminal,
				counts.PopulatedDomainsPresent,
				expectedPopulatedDomains,
			)
		}
		if !time.Now().Before(deadline) {
			return counts, false, nil
		}
		select {
		case <-ctx.Done():
			return counts, false, fmt.Errorf("evaluate: drain poll cancelled: %w", ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

// FormatResidualBreakdown renders grouped residual rows as one diagnostic line.
func FormatResidualBreakdown(rows []ResidualRow) string {
	if len(rows) == 0 {
		return ""
	}
	parts := make([]string, 0, len(rows))
	for _, r := range rows {
		label := fmt.Sprintf("%s/%s", r.Domain, r.Status)
		if r.FailureClass != "" {
			label += "/" + r.FailureClass
		}
		parts = append(parts, fmt.Sprintf("%s=%d", label, r.Count))
	}
	return strings.Join(parts, " ")
}

// CheckDrains evaluates the final drain counts into report using
// goldengate.EvaluateDrains and attaches residual breakdown details when
// non-zero residuals exist.
func CheckDrains(ctx context.Context, q DrainQuerier, counts gg.DrainCounts, snap gg.Snapshot, expectedPopulatedDomains int, report *gg.Report) {
	gg.EvaluateDrains(counts, snap.DrainAssertions, expectedPopulatedDomains, report)
	if counts.FactWorkItemsResidual > snap.DrainAssertions.FactWorkItems.Limit() && q != nil {
		if rows, err := q.ResidualBreakdown(ctx); err == nil && len(rows) > 0 {
			report.AddCheck("drains", "fact_work_items_residual_breakdown", false, false, FormatResidualBreakdown(rows))
		}
	}
}
