// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package family

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	readySQL = `
SELECT EXISTS (
    SELECT 1
    FROM fact_records_domain_family_backfill_markers
    WHERE marker_name = $1
)
`
	relationShapeSQL = `
SELECT c.relkind::text,
       (pg_relation_size(c.oid) + current_setting('block_size')::bigint - 1) / current_setting('block_size')::bigint
FROM pg_class AS c
WHERE c.oid = 'fact_records'::regclass
`
	seedProgressSQL = `
INSERT INTO fact_records_domain_family_backfill_progress (marker_name)
VALUES ($1)
ON CONFLICT (marker_name) DO NOTHING
`
	lockProgressSQL = `
SELECT cursor_fact_id, sweep_rows_updated, sweep_number
FROM fact_records_domain_family_backfill_progress
WHERE marker_name = $1
FOR UPDATE
`
	selectCTIDBatchSQL = `
SELECT ctid::text AS row_ctid, fact_id, fact_kind
FROM fact_records
WHERE ctid > $1::tid
  AND ctid < ('(' || $2::bigint || ',1)')::tid
  AND domain_family IS NULL
ORDER BY ctid ASC
LIMIT $3
`
	updateCTIDBatchSQL = `
UPDATE fact_records AS f
SET domain_family = v.domain_family
FROM unnest($1::tid[], $2::text[], $3::text[], $4::text[]) AS v(row_ctid, fact_id, fact_kind, domain_family)
WHERE f.ctid = v.row_ctid
  AND f.fact_id = v.fact_id
  AND f.domain_family IS NULL
  AND f.fact_kind = v.fact_kind
`
	updateProgressSQL = `
UPDATE fact_records_domain_family_backfill_progress
SET cursor_fact_id = $2,
    sweep_rows_updated = $3,
    sweep_number = $4,
    updated_at = NOW()
WHERE marker_name = $1
`
	markReadySQL = `
INSERT INTO fact_records_domain_family_backfill_markers (marker_name, contract_version, completed_at)
VALUES ($1, $2, NOW())
ON CONFLICT (marker_name) DO UPDATE
    SET contract_version = EXCLUDED.contract_version
`
)

// parseCTIDCursor decodes "ctid:(block,offset)" cursors. Empty cursors and
// legacy hex fact_id cursors start sequentially at block 0 ("(0,0)").
func parseCTIDCursor(raw string) (string, int64) {
	if !strings.HasPrefix(raw, ctidCursorPrefix) {
		return ctidStart, 0
	}
	body := strings.TrimPrefix(raw, ctidCursorPrefix)
	if !strings.HasPrefix(body, "(") || !strings.HasSuffix(body, ")") {
		return ctidStart, 0
	}
	inner := body[1 : len(body)-1]
	blockStr, offsetStr, ok := strings.Cut(inner, ",")
	if !ok {
		return ctidStart, 0
	}
	block, err := strconv.ParseInt(blockStr, 10, 64)
	if err != nil || block < 0 {
		return ctidStart, 0
	}
	offset, err := strconv.ParseInt(offsetStr, 10, 64)
	if err != nil || offset < 0 || offset > 65535 {
		return ctidStart, 0
	}
	return fmt.Sprintf("(%d,%d)", block, offset), block
}
