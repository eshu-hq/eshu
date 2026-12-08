// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/jackc/pgx/v5"
)

// WinnersReadEnv is the operator gate (#3389 Phase 2, #12095) that controls
// whether supply-chain impact reads use the maintained
// supply_chain_impact_canonical_winners and
// supply_chain_impact_finding_supports read models. Unset/empty defaults to
// true; set an explicit disabling value (e.g. "false") to opt back into the
// legacy fact_records path.
const WinnersReadEnv = "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ"

// WinnersReadEnabled parses the Phase 2 read gate value using the same bool
// semantics the env registry validates with (strconv.ParseBool), defaulting
// empty or whitespace-only values to true (#12095) so values like "", "1",
// "t", and "TRUE" enable the gate consistently with `eshu config validate`.
// Explicit false values ("false", "0", "f") and unparseable non-empty tokens
// return false.
func WinnersReadEnabled(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return true
	}
	enabled, err := strconv.ParseBool(trimmed)
	return err == nil && enabled
}

// FindingStore reads reducer-owned vulnerability impact
// findings.
type FindingStore interface {
	ListSupplyChainImpactFindings(context.Context, FindingFilter) ([]FindingRow, error)
}

// FindingFilter bounds impact reads to concrete evidence,
// impact truth, triage priority, or VEX/operator suppression state.
// DetectionProfile only narrows an already scoped read. SuppressionState
// filters by the reducer suppression decision (active, not_affected,
// accepted_risk, false_positive, ignored, expired, provider_dismissed,
// scope_mismatch, advisory_retracted); IncludeSuppressed admits findings
// whose suppression state hides them from the default view (not_affected,
// accepted_risk, false_positive, ignored, advisory_retracted). Expired,
// provider_dismissed, and
// scope_mismatch findings remain visible regardless because they keep
// operator audit signal.
type FindingFilter struct {
	CVEID, AdvisoryID                      string
	PackageID, RepositoryID, SubjectDigest string
	ImageRef                               string
	Status, Ecosystem, Severity            string
	WorkloadID, ServiceID, Environment     string
	DetectionProfile, PriorityBucket, Sort string
	SuppressionState, AfterFindingID       string
	MinPriorityScore, Limit                int
	IncludeSuppressed                      bool
	// KEV narrows the read to known-exploited findings ("true") or excludes
	// them ("false"), mirroring the advisory catalog kev flag. Empty disables
	// the filter. It is a rank filter: it applies to the picked row, so a
	// filtered list page carries exactly the rows the count reports for the
	// same filters.
	KEV string
	// Reachability narrows the read to one coarse reachability bucket
	// (reachable, unreachable, unknown); see ValidReachabilityState and the
	// partition documented in kev_reachability.go. Empty disables the filter.
	// Like KEV it is a rank filter on the picked row.
	Reachability string
	// OnlyEOL narrows list reads to findings that carry lifecycle EOL risk:
	// standalone eol:* advisories or findings with non-empty eol_risk.status
	// (nested under provenance or top-level).
	OnlyEOL bool
	// AllowedRepositoryIDs and AllowedScopeIDs carry scoped-token repository
	// and ingestion-scope grants. When both are empty the read is
	// unrestricted (shared token, all-scope admin, or local dev mode). When
	// either is populated the query intersects impact facts with the granted
	// set before ordering, limits, truncation, and cursor metadata so a
	// scoped caller never observes or counts out-of-grant findings — even
	// when the request anchors on a non-repository selector such as CVE,
	// advisory, package, image, service, workload, or environment.
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// FindingQueryer is the minimal Postgres surface PostgresFindingStore needs;
// *sql.DB satisfies it.
type FindingQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// PostgresFindingStore reads active impact finding facts from
// Postgres using scoped payload predicates.
type PostgresFindingStore struct {
	DB     FindingQueryer
	reader db.Queryer
	// Now supplies the single UTC clock value used to evaluate suppression
	// expiry for one list or explain call. It defaults to time.Now.
	Now func() time.Time
	// ReadFromWinners switches the list read to the maintained
	// supply_chain_impact_canonical_winners read model (#3389 Phase 2). When
	// false (the default) the read deduplicates at query time with the legacy
	// ROW_NUMBER query. The wiring sets this from an operator env gate so the
	// cutover is reversible and is only enabled once the reducer maintainer has
	// populated the winners table. The plain winners route (an unscoped call
	// whose filters are all key-determined) returns the same pages as the
	// legacy read on the parity corpus; the winners read replaces the
	// O(filtered set) dedup sort with a read over the winners table. The routes
	// that read the per-support table (scoped-token grants and unscoped
	// image_ref calls) and the unscoped precise supplement are not
	// byte-identical to legacy in every case: the PR-B2a "Behavior to know"
	// list (a blank repository id, a cve_id filter that is not key-determined,
	// rank filters that test the canonical pick) names the intentional
	// differences. The unscoped precise route is not O(page) (see
	// ListFindingsFromWinnersSupplementQuery).
	ReadFromWinners bool
	// Instruments receives the per-route read counter
	// (eshu_dp_supply_chain_impact_read_route_total). Nil skips the counter; the
	// route attribute is still set on the active span.
	Instruments *telemetry.Instruments
	// inSnapshot is set on the copy an explain call reads through when the call holds its own
	// read transaction: the explain selector read switches JIT off for that transaction only.
	inSnapshot bool
}

// NewPostgresFindingStore creates the Postgres-backed impact
// finding read model.
func NewPostgresFindingStore(
	db FindingQueryer,
) PostgresFindingStore {
	return PostgresFindingStore{DB: db}
}

// NewPostgresFindingStoreWithReadModel creates the store with
// the #3389 Phase 2 read gate set. readFromWinners=true serves the list from the
// maintained supply_chain_impact_canonical_winners read model; false keeps the
// legacy read-time dedup. The wiring resolves readFromWinners from an operator
// env gate.
func NewPostgresFindingStoreWithReadModel(
	db FindingQueryer,
	readFromWinners bool,
) PostgresFindingStore {
	return PostgresFindingStore{DB: db, ReadFromWinners: readFromWinners}
}

// NewPostgresFindingStoreWithReadStore reads through a guarded query-only port
// while preserving the selected winners read model.
func NewPostgresFindingStoreWithReadStore(reader db.Queryer, readFromWinners bool) PostgresFindingStore {
	return PostgresFindingStore{reader: reader, ReadFromWinners: readFromWinners}
}

type legacyFindingQueryer struct{ database FindingQueryer }

func (q legacyFindingQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.database.QueryContext(ctx, query, args...)
}

// readScope returns the queryer that runs a route's one read statement and the
// function that ends its scope. A route that wants jit off runs inside a short
// read transaction with a transaction-local jit = off (jit_off.go); every other
// route reads on the plain queryer and end does nothing.
func (s PostgresFindingStore) readScope(ctx context.Context, route ReadRoute) (db.Queryer, func(), error) {
	if !route.wantsJITOff() {
		return s.queryer(), func() {}, nil
	}
	queryer, _, end, err := withJITOff(ctx, s.reader, s.DB, s.queryer(), nil)
	return queryer, end, err
}

func (s PostgresFindingStore) queryer() db.Queryer {
	if s.reader != nil {
		return s.reader
	}
	return legacyFindingQueryer{database: s.DB}
}

// SuppressionReadAt returns the single UTC clock value one list or explain
// call uses to evaluate suppression expiry; now defaults to time.Now when
// nil.
func SuppressionReadAt(now func() time.Time) time.Time {
	if now == nil {
		return time.Now().UTC()
	}
	return now().UTC()
}

// SelectWinnersWatermarkQuery reads the global maintainer read watermark from
// supply_chain_impact_winners_materialization across all active shards
// (0..MAX(shard_count)-1, #11940). It returns MIN(materialized_at) only when
// every active shard row is present; if no row exists or any shard is missing,
// it returns zero rows so readers fail safe as building/unavailable.
const SelectWinnersWatermarkQuery = `
WITH target AS (
    SELECT MAX(shard_count) AS k
    FROM supply_chain_impact_winners_materialization
    WHERE singleton = 1
)
SELECT MIN(m.materialized_at)
FROM supply_chain_impact_winners_materialization AS m
CROSS JOIN target AS t
WHERE m.singleton = 1
  AND t.k IS NOT NULL
  AND m.shard_id >= 0
  AND m.shard_id < t.k
GROUP BY t.k
HAVING COUNT(*) = t.k`

// WinnersFreshness reports the freshness of the maintained
// winners read model for the impact-findings list. ServingFromWinners is false
// when the store reads live impact facts (legacy path), where the answer is
// always current and the caller MUST leave the truth envelope fresh. When
// ServingFromWinners is true, Present reports whether the maintainer watermark
// row exists (i.e. the maintainer has reswept at least once, independent of how
// many winners that resweep produced) and MaterializedAt carries the last
// resweep watermark (valid only when Present is true).
type WinnersFreshness struct {
	ServingFromWinners bool
	Present            bool
	MaterializedAt     time.Time
}

// SupplyChainImpactWinnersWatermark probes the winners read-model watermark for
// freshness reporting. It is a no-op (ServingFromWinners=false, no query) on the
// legacy live read, so the freshness probe costs nothing until the read gate is
// enabled. On the winners path it issues the bounded LIMIT 1 watermark query;
// ServingFromWinners is reported true even when the probe errors so the handler
// reports the freshness unavailable rather than falsely fresh.
func (s PostgresFindingStore) SupplyChainImpactWinnersWatermark(
	ctx context.Context,
) (WinnersFreshness, error) {
	if !s.ReadFromWinners {
		return WinnersFreshness{}, nil
	}
	if s.DB == nil && s.reader == nil {
		return WinnersFreshness{ServingFromWinners: true}, fmt.Errorf("supply chain impact finding database is required")
	}
	rows, err := s.queryer().QueryContext(ctx, SelectWinnersWatermarkQuery)
	if err != nil {
		return WinnersFreshness{ServingFromWinners: true}, fmt.Errorf("read supply chain impact winners watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return WinnersFreshness{ServingFromWinners: true}, fmt.Errorf("read supply chain impact winners watermark: %w", err)
		}
		// No rows: the maintainer has not populated the read model yet (building).
		return WinnersFreshness{ServingFromWinners: true, Present: false}, nil
	}
	var materializedAt time.Time
	if err := rows.Scan(&materializedAt); err != nil {
		return WinnersFreshness{ServingFromWinners: true}, fmt.Errorf("scan supply chain impact winners watermark: %w", err)
	}
	return WinnersFreshness{ServingFromWinners: true, Present: true, MaterializedAt: materializedAt}, nil
}

// ListSupplyChainImpactFindings returns one bounded page of active reducer
// impact findings.
func (s PostgresFindingStore) ListSupplyChainImpactFindings(
	ctx context.Context,
	filter FindingFilter,
) ([]FindingRow, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("supply chain impact finding database is required")
	}
	if !filter.HasScope() {
		return nil, fmt.Errorf("cve_id, advisory_id, package_id, repository_id, subject_digest, image_ref, impact_status, ecosystem, workload_id, service_id, environment, severity, priority_bucket, or min_priority_score > 0 is required")
	}
	if filter.Limit <= 0 || filter.Limit > supplyChainImpactFindingMaxLimit+1 {
		return nil, fmt.Errorf("limit must be between 1 and %d for internal pagination", supplyChainImpactFindingMaxLimit+1)
	}

	route := filter.route(s.ReadFromWinners)
	countRoute(ctx, s.Instruments, route)
	if route.readsSupports() {
		// The per-support table answers a grant, an image reference, and the
		// supplement of an unscoped precise call; it refuses, and never falls back
		// to winners or the fact read, while the table is not ready (#10880 PR-B
		// ruling, decision 1; ruling V).
		if err := s.requireSupportsReady(ctx); err != nil {
			return nil, err
		}
	}
	// The duration sample is the read: it starts after the readiness probe, so a
	// refused call records nothing and an accepted call does not include the probe.
	defer timeRoute(ctx, s.Instruments, route)()
	if route == RouteWinners {
		return s.listFindingsFromWinners(ctx, filter, route)
	}
	query := ListFindingsQuery
	switch route {
	case RouteLegacy, RouteSupportsFindingID, RouteSupportsSelector, RouteWinners:
		// the legacy fact read stays the default statement (gate off); the
		// finding-id route is an explain label no list or aggregate takes;
		// RouteWinners returns above via BuildListFindingsFromWinnersQuery
		if filter.OnlyEOL {
			query = ListEOLFindingsQuery
		}
	case RouteSupportsGrant:
		query = ListFindingsFromSupportsQuery
		if filter.OnlyEOL {
			query = ListEOLFindingsFromSupportsQuery
		}
	case RouteSupportsImage:
		query = ListFindingsFromSupportsImageQuery
		if filter.OnlyEOL {
			query = ListEOLFindingsFromSupportsImageQuery
		}
	case RouteWinnersSupplement:
		query = ListFindingsFromWinnersSupplementQuery
		if filter.OnlyEOL {
			query = ListEOLFindingsFromWinnersSupplementQuery
		}
	}
	args := []any{
		FindingFactKind,
		filter.CVEID,
		filter.PackageID,
		filter.RepositoryID,
		filter.SubjectDigest,
		filter.Status,
		filter.AdvisoryID,
		filter.Ecosystem,
		filter.ServiceID,
		filter.WorkloadID,
		filter.Environment,
		filter.Severity,
		filter.DetectionProfile,
		filter.PriorityBucket,
		filter.MinPriorityScore,
		filter.ImageRef,
		filter.AfterFindingID,
		NormalizeSort(filter.Sort),
		filter.Limit,
		filter.SuppressionState,
		filter.IncludeSuppressed,
		array.Of(filter.AllowedRepositoryIDs),
		array.Of(filter.AllowedScopeIDs),
		SuppressionReadAt(s.Now),
	}
	args = append(args, supplyChainImpactCallerAuthorizationArgs(ctx)...)
	// KEV ($31) and reachability ($32) ride after the caller-authorization
	// binds so the $1-$30 numbering every list read shares is untouched.
	args = append(args, filter.KEV, filter.Reachability)
	queryer, endRead, err := s.readScope(ctx, route)
	if err != nil {
		return nil, fmt.Errorf("list supply chain impact findings: %w", err)
	}
	defer endRead()
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list supply chain impact findings: %w", err)
	}
	return scanSupplyChainImpactFindingRows(rows, filter.Limit)
}

func (s PostgresFindingStore) listFindingsFromWinners(
	ctx context.Context,
	filter FindingFilter,
	route ReadRoute,
) ([]FindingRow, error) {
	query, bindArgs := BuildListFindingsFromWinnersQuery(filter, SuppressionReadAt(s.Now))
	args := make([]any, 0, len(bindArgs)+1)
	args = append(args, pgx.QueryExecModeCacheDescribe)
	args = append(args, bindArgs...)

	queryer, endRead, err := s.readScope(ctx, route)
	if err != nil {
		return nil, fmt.Errorf("list supply chain impact findings: %w", err)
	}
	defer endRead()
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list supply chain impact findings: %w", err)
	}
	return scanSupplyChainImpactFindingRows(rows, filter.Limit)
}

func scanSupplyChainImpactFindingRows(rows db.Rows, limit int) ([]FindingRow, error) {
	defer func() { _ = rows.Close() }()

	out := make([]FindingRow, 0, limit)
	for rows.Next() {
		var factID string
		var sourceConfidence string
		var payloadBytes []byte
		if err := rows.Scan(&factID, &sourceConfidence, &payloadBytes); err != nil {
			return nil, fmt.Errorf("list supply chain impact findings: %w", err)
		}
		row, err := DecodeFindingRow(factID, sourceConfidence, payloadBytes)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list supply chain impact findings: %w", err)
	}
	return out, nil
}

func (f FindingFilter) HasScope() bool {
	return f.CVEID != "" || f.AdvisoryID != "" || f.PackageID != "" ||
		f.RepositoryID != "" || f.SubjectDigest != "" || f.ImageRef != "" || f.Status != "" ||
		f.Ecosystem != "" || f.WorkloadID != "" || f.ServiceID != "" ||
		f.Environment != "" || f.Severity != "" || f.PriorityBucket != "" ||
		f.MinPriorityScore > 0
}
