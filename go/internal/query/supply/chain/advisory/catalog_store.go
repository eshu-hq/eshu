// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// PostgresCatalogStore reads a bounded, browsable page of canonical
// vulnerability advisories from active vulnerability source facts. It reuses the
// legacy advisory evidence queryer seam. The read-store constructor uses a
// query-only connection instead.
type PostgresCatalogStore struct {
	DB     EvidenceQueryer
	reader db.Queryer
}

// NewPostgresCatalogStore creates the Postgres-backed catalog read
// model.
func NewPostgresCatalogStore(db EvidenceQueryer) PostgresCatalogStore {
	return PostgresCatalogStore{DB: db}
}

// NewPostgresCatalogStoreWithReadStore routes catalog queries through a guarded query-only port.
func NewPostgresCatalogStoreWithReadStore(reader db.Queryer) PostgresCatalogStore {
	return PostgresCatalogStore{reader: reader}
}

// ListAdvisoryCatalog returns one bounded page of catalog rows ordered by
// descending CVSS then ascending advisory key. The query is read-only, bounded
// by the page limit, and cancellable through the request context.
func (s PostgresCatalogStore) ListAdvisoryCatalog(
	ctx context.Context,
	filter CatalogFilter,
) (CatalogPage, error) {
	filter = NormalizeCatalogFilter(filter)
	if s.DB == nil && s.reader == nil {
		return CatalogPage{}, fmt.Errorf("advisory catalog database is required")
	}
	if filter.Limit <= 0 || filter.Limit > CatalogMaxLimit+1 {
		return CatalogPage{}, fmt.Errorf("limit must be between 1 and %d for internal pagination", CatalogMaxLimit+1)
	}
	queryer := s.reader
	if queryer == nil {
		queryer = legacyEvidenceQueryer{database: s.DB}
	}
	rows, err := queryer.QueryContext(
		ctx,
		catalogListQuery(filter),
		filter.Severity,
		filter.Ecosystem,
		filter.Query,
		filter.KEVOnly,
		filter.AfterCVSS,
		filter.AfterKey,
		filter.Limit,
	)
	if err != nil {
		return CatalogPage{}, fmt.Errorf("list advisory catalog: %w", err)
	}
	defer func() { _ = rows.Close() }()

	page := CatalogPage{Rows: make([]CatalogRow, 0, filter.Limit)}
	for rows.Next() {
		var (
			advisoryKey   string
			cvssScore     float64
			severityLabel sql.NullString
			cveID         sql.NullString
			ghsaID        sql.NullString
			publishedAt   sql.NullString
			sources       array.StringArray
			ecosystems    array.StringArray
			packageIDs    array.StringArray
			kev           bool
		)
		if err := rows.Scan(
			&advisoryKey,
			&cvssScore,
			&severityLabel,
			&cveID,
			&ghsaID,
			&publishedAt,
			&sources,
			&ecosystems,
			&packageIDs,
			&kev,
		); err != nil {
			return CatalogPage{}, fmt.Errorf("list advisory catalog: %w", err)
		}
		page.Rows = append(page.Rows, CatalogRow{
			Key:           advisoryKey,
			CanonicalID:   advisoryKey,
			CVEID:         strings.TrimSpace(cveID.String),
			GHSAID:        strings.TrimSpace(ghsaID.String),
			SeverityLabel: strings.TrimSpace(severityLabel.String),
			CVSSScore:     cvssScore,
			KEV:           kev,
			Ecosystems:    trimmedStrings(ecosystems),
			PackageIDs:    trimmedStrings(packageIDs),
			PublishedAt:   strings.TrimSpace(publishedAt.String),
			Sources:       trimmedStrings(sources),
		})
	}
	if err := rows.Err(); err != nil {
		return CatalogPage{}, fmt.Errorf("list advisory catalog: %w", err)
	}
	return page, nil
}

// catalogListQuery picks the catalog SQL text for a normalized filter.
// Unfiltered pages (no severity, ecosystem, or query text with kev_only
// false) keep ListCatalogQuery byte-for-byte, so the unfiltered path keeps
// its exact text and plan. Any active content filter routes to
// ListCatalogFilteredQuery, whose candidate-key prefilter bounds the grouped
// input on selective pages while returning byte-identical rows. The cursor
// alone never selects the filtered text: it stays post-aggregation in both
// queries.
func catalogListQuery(filter CatalogFilter) string {
	if filter.Severity == "" && filter.Ecosystem == "" && filter.Query == "" && !filter.KEVOnly {
		return ListCatalogQuery
	}
	return ListCatalogFilteredQuery
}

// NormalizeCatalogFilter trims and canonicalizes catalog filter
// inputs. Severity, ecosystem, and query stay as supplied beyond trimming so
// the SQL owns case folding; the advisory key cursor is upper-cased to match
// the canonical key projection. Exported for the staying root catalog
// handler path and the root catalog tests.
func NormalizeCatalogFilter(filter CatalogFilter) CatalogFilter {
	filter.Severity = strings.TrimSpace(filter.Severity)
	filter.Ecosystem = strings.TrimSpace(filter.Ecosystem)
	filter.Query = strings.TrimSpace(filter.Query)
	filter.AfterKey = strings.ToUpper(strings.TrimSpace(filter.AfterKey))
	return filter
}

// trimmedStrings copies a Postgres text array into a trimmed Go slice, dropping
// blank entries. It returns nil for an empty result so JSON omitempty fields
// stay absent.
func trimmedStrings(values array.StringArray) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
