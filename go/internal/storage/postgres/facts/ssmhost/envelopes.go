// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ssmHostFactKinds are the SSM host inventory fact kinds the cross-scope
// supply-chain and sbom-attestation stages read: the platform observation
// anchors an AMI/EC2 host subject, and the application observations name the
// software that host reported.
var ssmHostFactKinds = []string{
	"aws_ssm_host_application",
	"aws_ssm_host_platform",
}

// listSSMHostFactEnvelopesQuery loads admitted SSM host envelopes for the
// given EC2 instance IDs, each host stream from its last complete capture
// (LastCaptureSQLTail), so a generation in which a host emits no
// rows does not drop it. The predicate is selective by instance, not a fleet
// scan: callers pass only the instance IDs their own scope's evidence names
// (SBOM attachment subjects), and the SSM host instance indexes (migrations
// 459 and 461) serve it scoped to exactly these two SSM kinds with tombstoned
// rows excluded. The kind IN-list repeats the partial predicate verbatim so
// the planner keeps the read inside the two SSM kinds.
const listSSMHostFactEnvelopesQuery = LastCaptureSQLHead + `
SELECT` + CandidateColumns + `
FROM fact_records AS fact
WHERE fact.fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')
	AND fact.payload->>'instance_id' = ANY($1::text[])
	AND fact.is_tombstone = FALSE` + LastCaptureSQLTail + `
ORDER BY candidate.fact_id ASC
LIMIT $2
`

// ListSSMHostFactEnvelopes loads the aws_ssm_host_application and
// aws_ssm_host_platform envelopes of each host's last complete capture for
// the given EC2 instance IDs,
// rehydrated as facts.Envelope values a cross-scope reducer consumer feeds
// through the normal fact-decode seam exactly as if the facts had loaded
// natively for its own scope.
//
// The read is narrowed to instanceIDs because the finding set of one pass
// depends only on hosts its own scope's evidence names (SBOM attachment
// subjects); an empty key set or a non-positive limit reads nothing. A newer
// complete capture replaces an older one and never merges with it; a scope
// with no active generation contributes nothing; tombstoned rows never
// return. An envelope's GenerationID names the capture it came from, which
// may be a superseded generation. The returned int
// counts rows skipped for a missing instance identity; a persistently
// non-zero skip count signals a systematic producer gap. truncated reports
// that the limit cut the set; the kept page is complete up to the limit.
func ListSSMHostFactEnvelopes(
	ctx context.Context,
	database db.ExecQueryer,
	instanceIDs []string,
	limit int,
) ([]facts.Envelope, int, bool, error) {
	instanceIDs = cleanStringFilterValues(instanceIDs)
	if len(instanceIDs) == 0 || limit <= 0 {
		return nil, 0, false, nil
	}
	// One row past the limit distinguishes a complete read from a cut one:
	// truncated is exact, never a boundary guess, so a complete pass is
	// never mislabeled partial.
	rows, err := database.QueryContext(ctx, listSSMHostFactEnvelopesQuery, instanceIDs, limit+1)
	if err != nil {
		return nil, 0, false, fmt.Errorf("list SSM host fact envelopes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var (
		envelopes []facts.Envelope
		skipped   int
		truncated bool
	)
	for rows.Next() {
		envelope, err := backfill.ScanFactEnvelope(rows)
		if err != nil {
			return nil, 0, false, fmt.Errorf("list SSM host fact envelopes: %w", err)
		}
		// The SQL predicate already restricts kinds to the two SSM host
		// kinds and instance_id to the requested key set, so a row that
		// fails this check signals query drift rather than bad input.
		if !isSSMHostFactKind(envelope.FactKind) {
			skipped++
			continue
		}
		if len(envelopes) >= limit {
			truncated = true
			break
		}
		envelopes = append(envelopes, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, fmt.Errorf("list SSM host fact envelopes: %w", err)
	}
	return envelopes, skipped, truncated, nil
}

// isSSMHostFactKind reports whether kind is one of the SSM host inventory
// kinds this reader serves.
func isSSMHostFactKind(kind string) bool {
	for _, allowed := range ssmHostFactKinds {
		if kind == allowed {
			return true
		}
	}
	return false
}

// cleanStringFilterValues trims each value, drops blanks, deduplicates, and
// sorts the result. It matches pgshared.CleanStringFilterValues without
// importing pgshared, which would cycle through workflow into reducer.
func cleanStringFilterValues(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		cleaned = append(cleaned, value)
	}
	slices.Sort(cleaned)
	return cleaned
}
