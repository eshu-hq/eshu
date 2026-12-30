// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	producerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/producers"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/filters"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// CodeCallSymbolDefinitionFactsSelect is the shared head of the definition
// scans: active, non-tombstoned file facts of each scope's active generation.
//
// The LATERAL subquery reads the file's parsed_file_data once so detoasting
// does not repeat per definition branch. OFFSET 0 stops the planner from
// folding the subquery back into its callers.
const CodeCallSymbolDefinitionFactsSelect = `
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
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
CROSS JOIN LATERAL (
  SELECT fact.payload->'parsed_file_data' AS pfd
  OFFSET 0
) AS parsed
WHERE fact.fact_kind = 'file'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
`

// CodeCallSymbolDefinitionFactsMatch is the shared tail of the definition
// scans: the per-definition key match plus the (observed_at, fact_id) keyset
// page. $1 is the key list, $2/$3 the cursor, and $4 the page size.
const CodeCallSymbolDefinitionFactsMatch = `  AND EXISTS (
    SELECT 1
    FROM (
      SELECT definition.item
      FROM jsonb_array_elements(
        CASE
          WHEN jsonb_typeof(parsed.pfd->'functions') = 'array'
          THEN parsed.pfd->'functions'
          ELSE '[]'::jsonb
        END
      ) AS definition(item)
      UNION ALL
      SELECT definition.item
      FROM jsonb_array_elements(
        CASE
          WHEN jsonb_typeof(parsed.pfd->'classes') = 'array'
          THEN parsed.pfd->'classes'
          ELSE '[]'::jsonb
        END
      ) AS definition(item)
      UNION ALL
      SELECT definition.item
      FROM jsonb_array_elements(
        CASE
          WHEN jsonb_typeof(parsed.pfd->'structs') = 'array'
          THEN parsed.pfd->'structs'
          ELSE '[]'::jsonb
        END
      ) AS definition(item)
      UNION ALL
      SELECT definition.item
      FROM jsonb_array_elements(
        CASE
          WHEN jsonb_typeof(parsed.pfd->'interfaces') = 'array'
          THEN parsed.pfd->'interfaces'
          ELSE '[]'::jsonb
        END
      ) AS definition(item)
      UNION ALL
      SELECT definition.item
      FROM jsonb_array_elements(
        CASE
          WHEN jsonb_typeof(parsed.pfd->'type_aliases') = 'array'
          THEN parsed.pfd->'type_aliases'
          ELSE '[]'::jsonb
        END
      ) AS definition(item)
    ) AS code_definition(item)
    WHERE code_definition.item->>'scip_symbol' = ANY($1::text[])
       OR code_definition.item->>'scip_symbol_key' = ANY($1::text[])
       OR code_definition.item->>'scip_moniker' = ANY($1::text[])
       OR code_definition.item->>'symbol' = ANY($1::text[])
       OR code_definition.item->>'package_export_symbol' = ANY($1::text[])
       OR code_definition.item->>'export_symbol' = ANY($1::text[])
       OR code_definition.item->>'stable_symbol_key' = ANY($1::text[])
       OR (
         COALESCE(NULLIF(code_definition.item->>'package_id', ''), '') <> ''
         AND COALESCE(NULLIF(COALESCE(code_definition.item->>'export_name', code_definition.item->>'exported_name'), ''), '') <> ''
         AND (
           'package:' || (code_definition.item->>'package_id') || '#' ||
           COALESCE(code_definition.item->>'export_name', code_definition.item->>'exported_name')
         ) = ANY($1::text[])
       )
  )
  AND (
    $2::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($2::timestamptz, $3::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $4
`

// ListActiveCodeCallSymbolDefinitionFactsQuery scans every active file fact in
// the corpus for keys no stored manifest can anchor.
var ListActiveCodeCallSymbolDefinitionFactsQuery = strings.Join([]string{
	CodeCallSymbolDefinitionFactsSelect, CodeCallSymbolDefinitionFactsMatch,
}, "")

// ListAnchoredActiveCodeCallSymbolDefinitionFactsQuery restricts the
// definition scan to the producer scopes in $5 so cost follows producer files
// instead of the whole corpus.
var ListAnchoredActiveCodeCallSymbolDefinitionFactsQuery = strings.Join([]string{
	CodeCallSymbolDefinitionFactsSelect, "  AND fact.scope_id = ANY($5::text[])\n", CodeCallSymbolDefinitionFactsMatch,
}, "")

// Candidate base generation ID placeholders for derived unanchored ($5) and
// anchored ($6) code-call definition base queries.
const (
	// CodeCallSymbolDeltaOverlayScopeParam binds candidate base generation IDs on the unanchored query.
	CodeCallSymbolDeltaOverlayScopeParam = 5
	// CodeCallAnchoredSymbolDeltaOverlayScopeParam binds candidate base generation IDs on the anchored query.
	CodeCallAnchoredSymbolDeltaOverlayScopeParam = 6
)

// CodeCallSymbolDeltaOverlayTelemetry returns the overlay Telemetry sink for
// code-call symbol definition loads.
func CodeCallSymbolDeltaOverlayTelemetry(instruments *telemetry.Instruments) overlay.Telemetry {
	sink := overlay.Telemetry{
		Read:      "code_call_symbol_definitions",
		Subject:   "code call symbol definition load",
		SpanEvent: "code_call_symbol_definition_read.delta_union",
	}
	if instruments != nil {
		sink.Counter = instruments.CodeCallSymbolDefinitionReadDeltaUnion
	}
	return sink
}

// CodeCallSymbolLoadHooks carries the root-owned leg execution and stats
// logging callbacks used by LoadActiveCodeCallSymbolDefinitionFacts.
type CodeCallSymbolLoadHooks struct {
	// OnSplit records the partitioned key counts before the snapshot begins.
	OnSplit func(packageKeys, goKeys, otherKeys int)
	// LoadLegs executes the active and base definition legs on snapshot.
	LoadLegs func(
		ctx context.Context,
		snapshot *overlay.Snapshot,
		packageKeys, goKeys, otherKeys []string,
		unanchoredBase, anchoredBase string,
		sink overlay.Telemetry,
	) (active, base []facts.Envelope, err error)
	// OnDone emits the load summary log line on success or failure.
	OnDone func(ctx context.Context, err error)
}

// LoadActiveCodeCallSymbolDefinitionFacts loads active file facts whose parsed
// definitions carry one of the requested stable symbol keys, overlaying
// delta-active scopes onto their base full generations under one read-only
// repeatable-read snapshot.
func LoadActiveCodeCallSymbolDefinitionFacts(
	ctx context.Context,
	env Env,
	symbolKeys []string,
	hooks CodeCallSymbolLoadHooks,
) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}

	symbolKeys = filters.CleanFactKinds(symbolKeys)
	if len(symbolKeys) == 0 {
		return nil, nil
	}

	packageKeys, goKeys, otherKeys := producerstore.Split(symbolKeys)
	if hooks.OnSplit != nil {
		hooks.OnSplit(len(packageKeys), len(goKeys), len(otherKeys))
	}
	finish := func(err error) {
		if hooks.OnDone != nil {
			hooks.OnDone(ctx, err)
		}
	}
	if hooks.LoadLegs == nil {
		err := fmt.Errorf("code call symbol definition leg loader is required")
		finish(err)
		return nil, err
	}
	unanchoredBase, err := overlay.DeriveBaseQuery(
		ListActiveCodeCallSymbolDefinitionFactsQuery, CodeCallSymbolDeltaOverlayScopeParam,
	)
	if err != nil {
		finish(err)
		return nil, err
	}
	anchoredBase, err := overlay.DeriveBaseQuery(
		ListAnchoredActiveCodeCallSymbolDefinitionFactsQuery, CodeCallAnchoredSymbolDeltaOverlayScopeParam,
	)
	if err != nil {
		finish(err)
		return nil, err
	}
	sink := CodeCallSymbolDeltaOverlayTelemetry(env.Instruments)
	var loaded []facts.Envelope
	err = overlay.WithSnapshot(ctx, env.overlayEnv(), func(snapshot *overlay.Snapshot) error {
		snapEnv := snapshot.Env()
		active, base, legsErr := hooks.LoadLegs(
			ctx, snapshot, packageKeys, goKeys, otherKeys, unanchoredBase, anchoredBase, sink,
		)
		if legsErr != nil {
			return legsErr
		}
		targets, targetsErr := snapshot.DeltaTargets(ctx)
		if targetsErr != nil {
			overlay.RecordFailure(ctx, sink)
			return targetsErr
		}
		overlaid, overlayErr := overlay.Base(ctx, snapEnv, sink, targets, active, base)
		if overlayErr != nil {
			return overlayErr
		}
		loaded = overlaid
		return nil
	})
	finish(err)
	return loaded, err
}

// LoadActiveCodeCallSymbolDefinitionFactsPages pages one definition scan to
// completion. Non-nil producerScopeIDs binds at $5 of the anchored query;
// non-nil baseGenerationIDs binds at $5 of the unanchored base query or $6 of
// the anchored base query.
func LoadActiveCodeCallSymbolDefinitionFactsPages(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	symbolKeys []string,
	producerScopeIDs []string,
	baseGenerationIDs []string,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := listActiveCodeCallSymbolDefinitionFactsPage(
			ctx,
			queryer,
			query,
			symbolKeys,
			producerScopeIDs,
			baseGenerationIDs,
			cursorObservedAt,
			cursorFactID,
		)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, page...)
		if len(page) < pgshared.ListFactsByKindPageSize {
			return loaded, nil
		}

		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}

func listActiveCodeCallSymbolDefinitionFactsPage(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	symbolKeys []string,
	producerScopeIDs []string,
	baseGenerationIDs []string,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	args := []any{symbolKeys, cursor, cursorFactID, pgshared.ListFactsByKindPageSize}
	if producerScopeIDs != nil {
		args = append(args, producerScopeIDs)
	}
	if baseGenerationIDs != nil {
		args = append(args, baseGenerationIDs)
	}
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list active code call symbol definition facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active code call symbol definition facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active code call symbol definition facts: %w", err)
	}

	return loaded, nil
}

// AppendUniqueFactEnvelopes appends the envelopes from extra whose FactID is
// not already present in loaded.
func AppendUniqueFactEnvelopes(loaded, extra []facts.Envelope) []facts.Envelope {
	if len(loaded) == 0 {
		return extra
	}
	seen := make(map[string]struct{}, len(loaded))
	for _, envelope := range loaded {
		seen[envelope.FactID] = struct{}{}
	}
	for _, envelope := range extra {
		if _, ok := seen[envelope.FactID]; ok {
			continue
		}
		seen[envelope.FactID] = struct{}{}
		loaded = append(loaded, envelope)
	}
	return loaded
}
