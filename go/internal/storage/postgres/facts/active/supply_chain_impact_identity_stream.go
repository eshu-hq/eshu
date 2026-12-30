// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// loadIdentityStream pages the canonical container-image
// identity support stream with its own keyset cursor, in the same snapshot.
// It is unchanged by #8880 apart from no longer sharing a statement with the
// legacy rows.
func loadIdentityStream(
	ctx context.Context,
	queryer db.Queryer,
	filter contractsupply.SupplyChainImpactFactFilter,
	stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats,
) ([]facts.Envelope, error) {
	var out []facts.Envelope
	var cursor *ContainerImageIdentitySupportCursor
	cursorFactID := ""
	for {
		if facts.PayloadBudgetSpent(stats, filter.PayloadBytesLimit) {
			return out, nil
		}
		started := time.Now()
		rows, err := queryer.QueryContext(ctx, ListCurrentContainerImageIdentitySupportFactsQuery,
			filter.SubjectDigests, filter.ImageRefs, filter.RepositoryIDs, filter.RepositoryIDs, filter.RepositoryIDs,
			cursorFactID, pgshared.ListFactsByKindPageSize,
		)
		if err != nil {
			return nil, fmt.Errorf("list active supply chain impact facts: identity page: %w", err)
		}
		count := 0
		var pageBytes int64
		for rows.Next() {
			envelope, size, scanErr := pgshared.ScanSizedSupplyChainImpactFact(rows)
			if scanErr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("list active supply chain impact facts: identity page: %w", scanErr)
			}
			pageBytes += int64(size)
			next, acceptErr := acceptIdentityFact(envelope, cursor, cursorFactID)
			if acceptErr != nil {
				_ = rows.Close()
				return nil, acceptErr
			}
			cursor, cursorFactID = &next, envelope.FactID
			out = append(out, envelope)
			count++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("list active supply chain impact facts: identity page: %w", err)
		}
		_ = rows.Close()
		stats.Branches = append(stats.Branches, contractsupply.SupplyChainImpactActiveEvidenceBranchStat{
			Branch: contractsupply.SupplyChainImpactActiveEvidenceIdentity, Rows: count, Duration: time.Since(started),
			PayloadBytes: pageBytes,
		})
		stats.RetainedPayloadBytes += pageBytes
		if count > pgshared.ListFactsByKindPageSize {
			return nil, fmt.Errorf("list active supply chain impact facts: identity page returned %d rows, limit %d", count, pgshared.ListFactsByKindPageSize)
		}
		if count < pgshared.ListFactsByKindPageSize {
			return out, nil
		}
	}
}

func acceptIdentityFact(
	envelope facts.Envelope,
	previous *ContainerImageIdentitySupportCursor,
	previousFactID string,
) (ContainerImageIdentitySupportCursor, error) {
	if envelope.FactKind != supplyChainImpactContainerImageIdentityFactKind {
		return ContainerImageIdentitySupportCursor{}, fmt.Errorf(
			"list active supply chain impact facts: identity stream fact kind = %q", envelope.FactKind)
	}
	cursor, err := ParseContainerImageIdentitySupportCursor(envelope.FactID)
	if err != nil {
		return ContainerImageIdentitySupportCursor{}, fmt.Errorf(
			"list active supply chain impact facts: invalid identity fact ID %q: %w", envelope.FactID, err)
	}
	if previous != nil && CompareContainerImageIdentitySupportCursors(*previous, cursor) >= 0 {
		return ContainerImageIdentitySupportCursor{}, fmt.Errorf(
			"list active supply chain impact facts: identity cursor did not advance after %q", previousFactID)
	}
	return cursor, nil
}
