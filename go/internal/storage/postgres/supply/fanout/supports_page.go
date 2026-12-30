// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The paged read of the supports table by key (#10880 PR-B2c, ruling
// arbiter-hotkey-page.md, option D). A reducer reader drains every support row
// that matches a set of keys, one page per statement:
//
//   - Each arm is a per-key ordered LIMIT scan on the arm's own partial btree
//     (column, fact_id): `unnest($n) AS k(v) CROSS JOIN LATERAL (SELECT s.fact_id
//     FROM supports s WHERE s.col = k.v [AND s.fact_id > $cursor] ORDER BY
//     s.fact_id LIMIT N)`. The LIMIT is the fence: nothing about the scope tables
//     appears inside it, so the planner cannot flip to one probe per active scope
//     and every page stops after N index entries per key.
//   - The Arms are UNION ALL, cut to the first len(arms)*N ids in fact_id order
//     (a support row matches at most once per arm), made distinct, and cut to N.
//     These N ids are the RAW page.
//   - The outer query joins the raw ids to the supports by primary key, LEFT
//     JOINs the two scope tables on their keys, and returns every raw row in
//     fact_id order with an is_active flag and the payload only when active.
//
// The reader appends only active rows, advances its cursor on the last RAW fact
// id, and stops when the raw page holds fewer than N rows or at the active-row
// cap (SupplyChainImpactSupportsDrainMaxActiveRows, a truncation error with the
// resume cursor), so a page full of superseded-generation rows never reads as
// the end of the drain and a hot key never grows the working set without bound.
// Each page is its own autocommit statement: no cursor and no transaction stays
// open between pages. At a package with 1,600,000 supports a page reads 5,958
// buffers and takes 3.8 ms warm, with no temp, under both plan_cache_mode settings
// (#10880 (retired evidence record)).

// SupplyChainImpactSupportsPackageIndexPredicate is the partial-index predicate
// of the supports table's package_id btree ((package_id, fact_id) WHERE
// package_id <> ”, migration 345, #10880 PR-B2c). The package arm of a supports
// page repeats it as a literal guard so the planner can prove the partial index
// usable; TestSupplyChainImpactSupportsPackageIndexMatchesTheMigration derives
// the migration and the arm from this one constant.
const SupplyChainImpactSupportsPackageIndexPredicate = `package_id <> ''`

// SupplyChainImpactSupportsRepositoryIndexPredicate is the partial-index predicate
// of the supports table's repository btree ((repository_id, fact_id) WHERE
// repository_id <> ”, migration 346, #10880 PR-B2c), repeated as the repository
// arm's literal guard the way the package arm repeats the package predicate.
// TestSupplyChainImpactSupportsRepositoryIndexMatchesTheMigration derives the
// migration and the arm from this one constant.
const SupplyChainImpactSupportsRepositoryIndexPredicate = `repository_id <> ''`

// SupplyChainImpactSupportsArm names one filter arm of a supports page read.
// Every arm is a per-key ordered LIMIT scan on the arm's own partial btree:
// unnest($n) AS k(v) CROSS JOIN LATERAL (SELECT ... WHERE s.Column = k.v
// [guard] [cursor] ORDER BY s.fact_id LIMIT N). The arm carries no other
// predicate: nothing but the column equality, the partial-index guard literal
// and the cursor appears inside the fence, so the planner cannot flip to one
// probe per active scope and every page stops after N index entries per key.
// A caller that must serve only a subset of an arm's rows (for example the
// reconciliation read's key intersection) drains the arm whole and filters in
// Go: a filter inside the lateral would bound returned rows but not examined
// rows, and a hot shared key would walk its whole index range for one page.
type SupplyChainImpactSupportsArm struct {
	// column is the supports column the arm matches a key against.
	Column string
	// guard is a literal predicate repeated in the arm so a partial index on the
	// column can be proven usable, or "" for an unconditional index.
	Guard string
	// param is the $n position of the arm's key array.
	Param int
}

// SupplyChainImpactSupportsDrainLogRows is the raw-row count at which a drain
// logs one structured line, so a hot key is findable without a dashboard.
const SupplyChainImpactSupportsDrainLogRows = 100000

// SupplyChainImpactSupportsDrainDefaultMaxActiveRows bounds one drain's working
// set: the drain stops with a resume cursor past this many ACTIVE envelopes
// instead of appending every active envelope, with its full JSON payload, into
// one slice. Inactive raw rows carry no payload and never materialize one, so
// the cap counts active rows only. The value matches the large-drain log
// threshold's number, not its unit (that line counts raw rows; the cap counts
// actives, so the log line fires first and the cap trips at the same time or
// later): what that line used to only observe now also stops. A 152,000
// finding repository measured about 365 MB through this path, so 100,000 rows
// bounds a single drain to hundreds of megabytes; past it the hot key fails
// fast and retryable with a resume cursor instead of OOMKilling the engine
// (11 OOMKills of the general engine, 7.6 GB heap, ~91% under encoding/json
// from drain via page).
const SupplyChainImpactSupportsDrainDefaultMaxActiveRows = 100000

// SupplyChainImpactSupportsDrainMaxActiveRows is the live cap, a package var
// (not a const) so tests can model a hot key with three pages instead of two
// hundred; the shipped binary keeps the default.
var SupplyChainImpactSupportsDrainMaxActiveRows = SupplyChainImpactSupportsDrainDefaultMaxActiveRows

// SupplyChainImpactSupportsDrainTruncatedError is the refusal a supports drain
// returns when it stops at the active-row cap. The drain serves nothing on this
// path (nil envelopes): a prefix served as complete would silently drop
// findings from a decision, a retraction, or a reopen. ResumeCursorFactID is
// the last delivered fact id, so a resume re-reads from `s.fact_id >
// ResumeCursorFactID` with no loss and no duplication. The refusal is retryable
// under its own failure class, but the class is deliberately NOT in the
// non-counting set: a deterministically-over-cap hot key would never converge,
// so each retry spends an attempt and dead-letters at maxAttempts under a clear
// name instead of retrying forever. The engine stays alive to serve everything
// else, which is the fix: the OOMKilled engine served nothing.
type SupplyChainImpactSupportsDrainTruncatedError struct {
	// Reader names the reader whose drain truncated (the reader label of
	// eshu_dp_supply_chain_impact_supports_reads_total).
	Reader string
	// ResumeCursorFactID is the last delivered fact id to resume after.
	ResumeCursorFactID string
	// Stats counts what the drain read before it stopped.
	Stats SupplyChainImpactSupportsDrainStats
}

// Error implements error.
func (e *SupplyChainImpactSupportsDrainTruncatedError) Error() string {
	return fmt.Sprintf("supply chain impact supports drain for reader %q stopped at the active-row cap (%d active rows over %d pages): resume from fact_id %q",
		e.Reader, e.Stats.ActiveRows, e.Stats.Pages, e.ResumeCursorFactID)
}

// Retryable marks the truncation retryable: the hot key is deferred, not dropped.
func (*SupplyChainImpactSupportsDrainTruncatedError) Retryable() bool { return true }

// FailureClass names the truncation class for the queue.
func (*SupplyChainImpactSupportsDrainTruncatedError) FailureClass() string {
	return "supply_chain_impact_supports_drain_truncated"
}

// SupplyChainImpactSupportsPageQuery renders the page statement for arms. A
// cursorParam of zero renders the first-page text, which carries no cursor
// predicate; a positive cursorParam renders the next-page text with a plain
// `s.fact_id > $cursorParam`. The page size is rendered as a literal so a
// generic plan sees it, and the cursor is never written as `$n = ” OR ...`,
// which a generic plan could only treat as a filter.
func SupplyChainImpactSupportsPageQuery(arms []SupplyChainImpactSupportsArm, cursorParam int) string {
	pageSize := strconv.Itoa(pgshared.ListFactsByKindPageSize)
	cursor := ""
	if cursorParam > 0 {
		cursor = " AND s.fact_id > $" + strconv.Itoa(cursorParam)
	}
	rendered := make([]string, 0, len(arms))
	for _, arm := range arms {
		guard := ""
		if arm.Guard != "" {
			guard = " AND s." + arm.Guard
		}
		rendered = append(rendered, "SELECT x.fact_id FROM unnest($"+strconv.Itoa(arm.Param)+"::text[]) AS k(v) CROSS JOIN LATERAL (\n"+
			"        SELECT s.fact_id FROM supply_chain_impact_finding_supports AS s\n"+
			"        WHERE s."+arm.Column+" = k.v"+guard+cursor+"\n"+
			"        ORDER BY s.fact_id LIMIT "+pageSize+") x")
	}
	return `WITH raw AS (
    SELECT d.fact_id FROM (
        SELECT DISTINCT t.fact_id FROM (
            SELECT a.fact_id FROM (
` + strings.Join(rendered, "\n            UNION ALL\n") + `
            ) AS a ORDER BY a.fact_id LIMIT ` + strconv.Itoa(len(arms)*pgshared.ListFactsByKindPageSize) + `
        ) AS t
    ) AS d ORDER BY d.fact_id LIMIT ` + pageSize + `
)
SELECT r.fact_id, s.scope_id, s.generation_id, s.source_confidence,
       (sc.scope_id IS NOT NULL AND g.generation_id IS NOT NULL) AS is_active,
       CASE WHEN sc.scope_id IS NOT NULL AND g.generation_id IS NOT NULL THEN s.payload END AS payload
FROM raw AS r
JOIN supply_chain_impact_finding_supports AS s ON s.fact_id = r.fact_id
LEFT JOIN ingestion_scopes AS sc ON sc.scope_id = s.scope_id AND sc.active_generation_id = s.generation_id
LEFT JOIN scope_generations AS g ON g.scope_id = s.scope_id AND g.generation_id = s.generation_id AND g.status = 'active'
ORDER BY r.fact_id
`
}

// SupplyChainImpactSupportsDrain is one reader's drain of the supports table:
// the Arms it filters on and the key arrays bound to them, in $n order.
type SupplyChainImpactSupportsDrain struct {
	reader      string
	Arms        []SupplyChainImpactSupportsArm
	FirstQuery  string
	nextQuery   string
	KeyArgs     []any
	instruments *telemetry.Instruments
	// afterPage, when set, runs after each page is read and before the next one
	// starts. It is a test seam for the concurrency proof; production leaves it nil.
	afterPage func(page int)
}

// NewSupplyChainImpactSupportsDrain prepares a drain whose Arms bind keyArgs, one
// array per arm in order; the cursor is the next parameter after them.
func NewSupplyChainImpactSupportsDrain(
	instruments *telemetry.Instruments,
	reader string,
	arms []SupplyChainImpactSupportsArm,
	keyArgs ...any,
) SupplyChainImpactSupportsDrain {
	return SupplyChainImpactSupportsDrain{
		reader:      reader,
		Arms:        arms,
		FirstQuery:  SupplyChainImpactSupportsPageQuery(arms, 0),
		nextQuery:   SupplyChainImpactSupportsPageQuery(arms, len(keyArgs)+1),
		KeyArgs:     keyArgs,
		instruments: instruments,
	}
}

// SupplyChainImpactSupportsDrainStats is what one drain, or one call of several
// drains, read: the page and row counts, the keys it filtered on and its wall time.
// failed marks a drain or call that stopped on an error; its counts are what it read
// before stopping. truncated marks a drain or call that stopped at the
// active-row cap; its counts are what it delivered (active) and read (raw)
// before stopping, and the resume cursor lives on the truncation error.
type SupplyChainImpactSupportsDrainStats struct {
	Pages, RawRows, ActiveRows, Keys int
	Elapsed                          time.Duration
	Failed                           bool
	Truncated                        bool
}

// Add folds another drain's counts into the call total. Wall time is the caller's:
// a call measures it once around all of its drains.
func (s *SupplyChainImpactSupportsDrainStats) Add(other SupplyChainImpactSupportsDrainStats) {
	s.Pages += other.Pages
	s.RawRows += other.RawRows
	s.ActiveRows += other.ActiveRows
	s.Keys += other.Keys
}

// Kinds of one drain sample, the sample field of the large-drain log line.
const (
	// SupplyChainImpactSupportsSampleDrain is a sample of one drain: the
	// reconciliation loader's supports stream.
	SupplyChainImpactSupportsSampleDrain = "drain"
	// SupplyChainImpactSupportsSampleCall is a sample of one whole call over every
	// repository it drained: the service-catalog loader.
	SupplyChainImpactSupportsSampleCall = "call"
)

// RecordSupplyChainImpactSupportsDrain records one sample of the drain signals for
// reader: the raw-rows and duration histograms and, at 100,000 raw rows or more
// (or on a failed drain that read any, or on any truncation), the large-drain
// log line. A truncation always logs, whatever it read, so the hot key it
// stopped on is findable from the log on the dead-letter path. scope is the sample
// field of that line, SupplyChainImpactSupportsSampleDrain or ...SampleCall, and says
// what the sample covers. A sample is one drain for
// the reconciliation loader and one whole GetSupplyChainAdvisoriesForRepos call
// (every repository it drains) for the service-catalog loader, so the per-call
// return triggers of the ruling (a call past 1,000,000 raw rows, a call near half
// the handler timeout) read straight off these signals. A failed drain, including
// one the handler timeout cancelled, still records the rows it read before it
// stopped, so the hot key can be found from the log on the dead-letter path.
func RecordSupplyChainImpactSupportsDrain(
	ctx context.Context,
	instruments *telemetry.Instruments,
	reader, scope string,
	stats SupplyChainImpactSupportsDrainStats,
) {
	instruments.RecordSupplyChainImpactSupportsDrainRawRows(ctx, reader, int64(stats.RawRows))
	instruments.RecordSupplyChainImpactSupportsDrainDuration(ctx, reader, stats.Elapsed)
	if stats.RawRows >= SupplyChainImpactSupportsDrainLogRows || (stats.Failed && stats.RawRows > 0) || stats.Truncated {
		outcome := "served"
		switch {
		case stats.Truncated:
			outcome = "truncated"
		case stats.Failed:
			outcome = "failed"
		}
		log.Printf("event_name=supply_chain_impact_supports.large_drain reader=%s sample=%s outcome=%s keys=%d pages=%d raw_rows=%d active_rows=%d duration_ms=%d",
			reader, scope, outcome, stats.Keys, stats.Pages, stats.RawRows, stats.ActiveRows, stats.Elapsed.Milliseconds())
	}
}

// DrainPages is the bounded streaming core every supports reader drains
// through: it reads page by page on the last-raw-id cursor and hands each
// page's active envelopes, in fact_id order, to yield before reading the next,
// so no caller holds more than one page of envelopes plus its own folded
// output. Inactive raw rows are read and dropped per page and never count
// toward the cap: they carry no payload. The drain stops, without serving a
// prefix as complete, when delivering the next active row would pass the
// active-row cap: it returns the stats of what it delivered and read,
// truncated, with the resume cursor (the last delivered fact id) on a
// *SupplyChainImpactSupportsDrainTruncatedError. A yield error stops the drain
// like a page error, marked failed.
func (d SupplyChainImpactSupportsDrain) DrainPages(
	ctx context.Context,
	queryer db.Queryer,
	yield func([]facts.Envelope) error,
) (SupplyChainImpactSupportsDrainStats, error) {
	started := time.Now()
	max := SupplyChainImpactSupportsDrainMaxActiveRows
	if max < 1 {
		max = SupplyChainImpactSupportsDrainDefaultMaxActiveRows
	}
	var cursorFactID, lastDelivered string
	pages, rawRows, delivered := 0, 0, 0
	stats := func(failed, truncated bool) SupplyChainImpactSupportsDrainStats {
		return SupplyChainImpactSupportsDrainStats{
			Pages: pages, RawRows: rawRows, ActiveRows: delivered, Keys: d.keyCount(),
			Elapsed: time.Since(started), Failed: failed, Truncated: truncated,
		}
	}
	truncate := func() (SupplyChainImpactSupportsDrainStats, error) {
		truncated := stats(false, true)
		return truncated, &SupplyChainImpactSupportsDrainTruncatedError{
			Reader: d.reader, ResumeCursorFactID: lastDelivered, Stats: truncated,
		}
	}
	for {
		query, args := d.FirstQuery, d.KeyArgs
		if cursorFactID != "" {
			query, args = d.nextQuery, append(append(make([]any, 0, len(d.KeyArgs)+1), d.KeyArgs...), cursorFactID)
		}
		pageRaw, lastRawID, active, err := d.Page(ctx, queryer, query, args)
		if err != nil {
			return stats(true, false), err
		}
		pages++
		rawRows += pageRaw
		if d.afterPage != nil {
			d.afterPage(pages)
		}
		if len(active) == 0 {
			if pageRaw < pgshared.ListFactsByKindPageSize {
				return stats(false, false), nil
			}
			cursorFactID = lastRawID
			continue
		}
		if delivered >= max {
			return truncate()
		}
		serve := active
		if delivered+len(serve) > max {
			serve = serve[:max-delivered]
		}
		if yield != nil {
			if err := yield(serve); err != nil {
				return stats(true, false), err
			}
		}
		delivered += len(serve)
		lastDelivered = serve[len(serve)-1].FactID
		if len(serve) < len(active) {
			return truncate()
		}
		if pageRaw < pgshared.ListFactsByKindPageSize {
			return stats(false, false), nil
		}
		cursorFactID = lastRawID
	}
}

// keyCount is the number of keys the drain filters on, summed over its arms.
func (d SupplyChainImpactSupportsDrain) keyCount() int {
	count := 0
	for _, arg := range d.KeyArgs {
		if keys, ok := arg.([]string); ok {
			count += len(keys)
		}
	}
	return count
}

// Page reads one page statement and returns the raw row count, the last raw
// fact id, and the active rows as envelopes.
func (d SupplyChainImpactSupportsDrain) Page(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	args []any,
) (int, string, []facts.Envelope, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, "", nil, fmt.Errorf("read supply chain impact supports page: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var active []facts.Envelope
	raw := 0
	lastRaw := ""
	for rows.Next() {
		var factID, scopeID, generationID, sourceConfidence string
		var isActive bool
		var rawPayload []byte
		if err := rows.Scan(&factID, &scopeID, &generationID, &sourceConfidence, &isActive, &rawPayload); err != nil {
			return 0, "", nil, fmt.Errorf("scan supply chain impact supports page: %w", err)
		}
		raw++
		lastRaw = factID
		if !isActive {
			continue
		}
		payload, err := payloadstore.UnmarshalFactPayload(rawPayload)
		if err != nil {
			return 0, "", nil, fmt.Errorf("decode supply chain impact support payload: %w", err)
		}
		// A read-side carrier: FactID is the id of the stored impact-finding fact that this
		// supports row mirrors, scanned from the table, so the page mints no id. The fact id
		// producer guard lists this function as a forwarder (go/internal/facts).
		active = append(active, facts.Envelope{
			FactID:           factID,
			ScopeID:          scopeID,
			GenerationID:     generationID,
			FactKind:         facts.ReducerSupplyChainImpactFindingFactKind,
			SourceConfidence: sourceConfidence,
			Payload:          payload,
		})
	}
	if err := rows.Err(); err != nil {
		return 0, "", nil, fmt.Errorf("read supply chain impact supports page: %w", err)
	}
	return raw, lastRaw, active, nil
}
