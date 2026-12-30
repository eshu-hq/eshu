// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"slices"
	"time"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// loadPayloadPages fetches resolved facts by composite
// primary key (domain_family, fact_id) in supplyChainImpactPayloadPageSize
// logical pages in byte order, grouping IDs per family so each scalar probe
// prunes to one leaf in both auto and force_generic_plan (#13035). Stops before
// the first page after retainedLimit raw payload bytes (#9781).
func loadPayloadPages(
	ctx context.Context, queryer db.Queryer, ids []SupplyChainImpactResolvedID,
	stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats, retainedLimit int64,
) ([]facts.Envelope, error) {
	out := make([]facts.Envelope, 0, len(ids))
	for start := 0; start < len(ids); start += SupplyChainImpactPayloadPageSize {
		if facts.PayloadBudgetSpent(stats, retainedLimit) {
			return out, nil
		}
		page := ids[start:min(start+SupplyChainImpactPayloadPageSize, len(ids))]
		started := time.Now()
		byID, pageBytes, err := payloadPage(ctx, queryer, page)
		if err != nil {
			return nil, err
		}
		stats.RetainedPayloadBytes += pageBytes
		stats.PayloadPages++
		stats.Branches = append(stats.Branches, contractsupply.SupplyChainImpactActiveEvidenceBranchStat{
			Branch: contractsupply.SupplyChainImpactActiveEvidencePayloadPage, Rows: len(byID), Duration: time.Since(started),
			PayloadBytes: pageBytes,
		})
		for _, item := range page {
			envelope, ok := byID[item.ID]
			if !ok {
				return nil, fmt.Errorf("list active supply chain impact facts: payload page is missing resolved fact %q", item.ID)
			}
			out = append(out, envelope)
		}
	}
	return out, nil
}

// payloadPage returns the page's envelopes by fact ID and the
// raw payload bytes they were decoded from, issuing one composite primary-key
// probe per distinct domain_family present in items in sorted family order.
func payloadPage(ctx context.Context, queryer db.Queryer, items []SupplyChainImpactResolvedID) (map[string]facts.Envelope, int64, error) {
	byFamily := make(map[string][]string, 4)
	families := make([]string, 0, 4)
	for _, item := range items {
		if _, exists := byFamily[item.DomainFamily]; !exists {
			families = append(families, item.DomainFamily)
		}
		byFamily[item.DomainFamily] = append(byFamily[item.DomainFamily], item.ID)
	}
	slices.Sort(families)

	byID := make(map[string]facts.Envelope, len(items))
	var pageBytes int64
	for _, family := range families {
		familyIDs := byFamily[family]
		rows, err := queryer.QueryContext(ctx, factimpact.PayloadPageSQL, familyIDs, family)
		if err != nil {
			return nil, 0, fmt.Errorf("list active supply chain impact facts: payload page: %w", err)
		}
		for rows.Next() {
			envelope, size, scanErr := pgshared.ScanSizedSupplyChainImpactFact(rows)
			if scanErr != nil {
				_ = rows.Close()
				return nil, 0, fmt.Errorf("list active supply chain impact facts: payload page: %w", scanErr)
			}
			if _, duplicate := byID[envelope.FactID]; duplicate {
				_ = rows.Close()
				return nil, 0, fmt.Errorf("list active supply chain impact facts: payload page returned %q twice", envelope.FactID)
			}
			byID[envelope.FactID] = envelope
			pageBytes += int64(size)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, 0, fmt.Errorf("list active supply chain impact facts: payload page: %w", err)
		}
		_ = rows.Close()
	}
	if len(byID) != len(items) {
		return nil, 0, fmt.Errorf("list active supply chain impact facts: payload page returned %d of %d facts", len(byID), len(items))
	}
	return byID, pageBytes, nil
}

// foldFilePages fetches resolved file facts in byte-ordered
// primary-key pages and folds each row into fold as it is scanned, so no page
// of decoded file payloads is ever held (#9781). The ids must already be in
// byte order: the fold's tie-breaks depend on file order, and the ordered
// statement returns rows in the order the loader sorted them. A page that
// comes back out of order, short, or with a different fact fails the call, so
// a snapshot or collation drift cannot silently change reachability evidence.
func foldFilePages(
	ctx context.Context, queryer db.Queryer, ids []string,
	fold contractsupply.FileFoldSnapshot, stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats,
) error {
	for start := 0; start < len(ids); start += SupplyChainImpactPayloadPageSize {
		page := ids[start:min(start+SupplyChainImpactPayloadPageSize, len(ids))]
		started := time.Now()
		pageBytes, err := foldFilePage(ctx, queryer, page, fold, stats)
		if err != nil {
			return err
		}
		stats.PayloadPages++
		stats.Branches = append(stats.Branches, contractsupply.SupplyChainImpactActiveEvidenceBranchStat{
			Branch: contractsupply.SupplyChainImpactActiveEvidenceFileFold, Rows: len(page), Duration: time.Since(started),
			PayloadBytes: pageBytes,
		})
	}
	return nil
}

func foldFilePage(
	ctx context.Context, queryer db.Queryer, page []string,
	fold contractsupply.FileFoldSnapshot, stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats,
) (int64, error) {
	return foldFilePageForKind(ctx, queryer, page, factload.FactKindFile, fold, stats)
}

func foldFilePageForKind(
	ctx context.Context, queryer db.Queryer, page []string, fileFactKind string,
	fold contractsupply.FileFoldSnapshot, stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats,
) (int64, error) {
	fileDomainFamily, err := facts.DomainFamilyForFactKind(fileFactKind)
	if err != nil {
		return 0, fmt.Errorf("list active supply chain impact facts: file fold page: %w", err)
	}
	rows, err := queryer.QueryContext(ctx, factimpact.PayloadPageOrderedSQL, page, fileDomainFamily)
	if err != nil {
		return 0, fmt.Errorf("list active supply chain impact facts: file fold page: %w", err)
	}
	defer func() { _ = rows.Close() }()
	scanned := 0
	var pageBytes int64
	for rows.Next() {
		envelope, size, err := scanTypedSizedSupplyChainImpactFact(rows)
		if err != nil {
			return 0, fmt.Errorf("list active supply chain impact facts: file fold page: %w", err)
		}
		if scanned >= len(page) || envelope.FactID != page[scanned] {
			return 0, fmt.Errorf("list active supply chain impact facts: file fold page returned %q out of order at row %d", envelope.FactID, scanned)
		}
		scanned++
		pageBytes += int64(size)
		stats.FoldedPayloadBytes += int64(size)
		folded, foldErr := facts.FoldAdd(fold, envelope)
		if foldErr != nil {
			return 0, foldErr
		}
		if folded {
			stats.FoldedFiles++
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("list active supply chain impact facts: file fold page: %w", err)
	}
	if scanned != len(page) {
		return 0, fmt.Errorf("list active supply chain impact facts: file fold page returned %d of %d facts", scanned, len(page))
	}
	return pageBytes, nil
}
