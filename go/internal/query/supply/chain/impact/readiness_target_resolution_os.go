// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const readinessOSPackageAnalysisAuthMarker = "WHERE fact.fact_kind = 'scanner_worker.analysis'\n      AND fact.is_tombstone = FALSE\n      AND generation.status IN ('active', 'superseded')"

// readinessDigestOSPackageTargetQuery resolves active-generation
// vulnerability.os_package target metadata for an image-anchored readiness
// request, mirroring the scan-tier attribution rules in
// readiness_postgres_query_source_scantier.go (#8878, #9685, #9691):
//   - $1: text[] resolved image digests from resolveReadinessImageDigests
//   - $2: text direct subject_digest (empty for image_ref-only requests)
//   - $3: text image_ref (empty for subject_digest-only requests)
//
// Active vulnerability.os_package rows only; superseded scanner_worker.analysis
// generations contribute image identity on provably single-digest scopes only
// and never emit superseded package rows.
const readinessDigestOSPackageTargetQuery = `
WITH target_image_digests AS (
    SELECT DISTINCT NULLIF(TRIM(digest), '') AS digest
    FROM UNNEST($1::text[]) AS digest
    WHERE NULLIF(TRIM(digest), '') IS NOT NULL
    UNION
    SELECT DISTINCT NULLIF(TRIM($2), '') AS digest
    WHERE $2 <> ''
),
os_package_active AS (
    SELECT fact.payload, fact.scope_id, fact.generation_id
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.os_package'
      AND fact.domain_family = 'supply_chain'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
),
scanner_worker_analysis_in_scope AS (
    SELECT fact.payload, fact.scope_id, fact.generation_id
    FROM fact_records AS fact
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = generation.scope_id
    WHERE fact.fact_kind = 'scanner_worker.analysis'
      AND fact.is_tombstone = FALSE
      AND generation.status IN ('active', 'superseded')
      AND fact.domain_family = 'supply_chain'
      AND scope.collector_kind = 'scanner_worker'
),
scope_with_multiple_digests AS (
    SELECT scope_id
    FROM scanner_worker_analysis_in_scope
    WHERE COALESCE(payload->>'image_digest', '') <> ''
    GROUP BY scope_id
    HAVING COUNT(DISTINCT payload->>'image_digest') > 1
)
SELECT DISTINCT
    COALESCE(os_package.payload->>'name', ''),
    COALESCE(os_package.payload->>'source_package', ''),
    COALESCE(os_package.payload->>'purl', ''),
    COALESCE(os_package.payload->>'distro', ''),
    COALESCE(os_package.payload->>'vendor_advisory_source', '')
FROM os_package_active AS os_package
WHERE EXISTS (
    SELECT 1
    FROM scanner_worker_analysis_in_scope AS analysis
    WHERE analysis.scope_id = os_package.scope_id
      AND analysis.generation_id = os_package.generation_id
      AND ($2 = '' OR analysis.payload->>'image_digest' = $2)
      AND (
          analysis.payload->>'image_digest' IN (SELECT digest FROM target_image_digests)
          OR ($3 <> '' AND analysis.payload->>'image_reference' = $3
              AND NOT EXISTS (
                  SELECT 1
                  FROM scope_with_multiple_digests AS guarded
                  WHERE guarded.scope_id = os_package.scope_id
              ))
      )
)
   OR (
    NOT EXISTS (
        SELECT 1
        FROM scope_with_multiple_digests AS mixed
        WHERE mixed.scope_id = os_package.scope_id
    )
    AND EXISTS (
        SELECT 1
        FROM scanner_worker_analysis_in_scope AS analysis
        WHERE analysis.scope_id = os_package.scope_id
          AND ($2 = '' OR analysis.payload->>'image_digest' = $2)
          AND (
              analysis.payload->>'image_digest' IN (SELECT digest FROM target_image_digests)
              OR ($3 <> '' AND analysis.payload->>'image_reference' = $3)
          )
    )
)
`

// readinessCurrentDigestOSPackageTargetQuery splices the shared
// currentScannerFactPredicate onto scanner_worker_analysis_in_scope with its
// caller-authorization placeholders ($26..$31) renumbered to $4..$9.
var readinessCurrentDigestOSPackageTargetQuery = currentScannerOSPackageTargetSQL(readinessDigestOSPackageTargetQuery)

func currentScannerOSPackageTargetSQL(query string) string {
	if strings.Count(query, readinessOSPackageAnalysisAuthMarker) != 1 {
		panic("scanner OS-package target SQL authorization marker changed")
	}
	predicate := renumberCurrentScannerFactPredicate(currentScannerFactPredicate, 4)
	return strings.Replace(
		query,
		readinessOSPackageAnalysisAuthMarker,
		readinessOSPackageAnalysisAuthMarker+predicate,
		1,
	)
}

func renumberCurrentScannerFactPredicate(predicate string, firstPlaceholder int) string {
	const (
		sourceStart = 26
		sourceCount = 6
	)
	replacements := make([]string, 0, sourceCount*2)
	for offset := range sourceCount {
		replacements = append(
			replacements,
			fmt.Sprintf("$%d", sourceStart+offset),
			fmt.Sprintf("$%d", firstPlaceholder+offset),
		)
	}
	return strings.NewReplacer(replacements...).Replace(predicate)
}

type readinessOSPackageRow struct {
	name                 string
	sourcePackage        string
	purl                 string
	distro               string
	vendorAdvisorySource string
}

func readinessImageOSPackageTargetStatement(
	ctx context.Context,
	query ReadinessQuery,
	digests []string,
	protected bool,
) (string, []any) {
	args := []any{
		array.Of(digests),
		strings.TrimSpace(query.SubjectDigest),
		strings.TrimSpace(query.ImageRef),
	}
	if !protected {
		return readinessDigestOSPackageTargetQuery, args
	}
	args = append(args, supplyChainImpactCallerAuthorizationArgs(ctx)...)
	return readinessCurrentDigestOSPackageTargetQuery, args
}

func resolveReadinessImageOSPackages(
	ctx context.Context,
	database db.Queryer,
	query ReadinessQuery,
	digests []string,
	protected bool,
) (map[string]readinessTargetPackage, error) {
	statement, args := readinessImageOSPackageTargetStatement(ctx, query, digests, protected)
	rows, err := database.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	var sources []readinessOSPackageRow
	for rows.Next() {
		var row readinessOSPackageRow
		if err := rows.Scan(
			&row.name,
			&row.sourcePackage,
			&row.purl,
			&row.distro,
			&row.vendorAdvisorySource,
		); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan OS target package: %w", err)
		}
		sources = append(sources, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close OS target package rows: %w", err)
	}
	return resolveReadinessOSPackageRows(sources), nil
}

func resolveReadinessOSPackageRows(rows []readinessOSPackageRow) map[string]readinessTargetPackage {
	resolved := make(map[string]readinessTargetPackage, len(rows))
	for _, row := range rows {
		for _, entry := range resolveReadinessOSPackageRow(row) {
			resolved[entry.packageID] = mergeReadinessTargetPackage(resolved[entry.packageID], entry)
		}
	}
	return resolved
}

func resolveReadinessOSPackageRow(row readinessOSPackageRow) []readinessTargetPackage {
	vendor := readinessOSPackageVendor(row.vendorAdvisorySource, row.distro)
	packages := make([]readinessTargetPackage, 0, 2)

	binaryPkg, ok := resolveReadinessOSBinaryPackage(row.purl, row.name, vendor)
	if ok {
		packages = append(packages, binaryPkg)
	}

	if source, valid := validReadinessOSSourcePackageName(row.sourcePackage); valid {
		sourceVendor := ""
		if ok {
			sourceVendor = readinessOSPackageVendorFromPackageID(binaryPkg.packageID)
		}
		if sourceVendor == "" {
			sourceVendor = vendor
		}
		if sourcePkg, sourceOK := resolveReadinessOSVendorPackage(sourceVendor, source); sourceOK {
			packages = append(packages, sourcePkg)
		}
	}
	return packages
}

func resolveReadinessOSBinaryPackage(purl, name, vendor string) (readinessTargetPackage, bool) {
	purl = strings.TrimSpace(purl)
	if purl != "" {
		packageID, err := packageidentity.PackageIDFromPURL(purl)
		if err == nil && packageID != "" && !isDefaultOSRegistryPackageID(packageID) {
			if keys := packageidentity.ConsumptionKeysFromPURL(purl); len(keys) > 0 {
				return readinessTargetPackageFromKeys(packageID, keys, true), true
			}
		}
	}
	return resolveReadinessOSVendorPackage(vendor, name)
}

func resolveReadinessOSVendorPackage(vendor, rawName string) (readinessTargetPackage, bool) {
	vendor = packageidentity.LowerASCII(strings.TrimSpace(vendor))
	rawName = strings.TrimSpace(rawName)
	if vendor == "" || vendor == packageidentity.DefaultRegistry(packageidentity.EcosystemOS) || rawName == "" {
		return readinessTargetPackage{}, false
	}
	identity, err := packageidentity.Normalize(packageidentity.RawIdentity{
		Ecosystem: packageidentity.EcosystemOS,
		Registry:  vendor,
		RawName:   rawName,
	})
	if err != nil || identity.PackageID == "" {
		return readinessTargetPackage{}, false
	}
	keys := packageidentity.ConsumptionKeys(string(packageidentity.EcosystemOS), rawName)
	if len(keys) == 0 {
		return readinessTargetPackage{}, false
	}
	return readinessTargetPackageFromKeys(identity.PackageID, keys, true), true
}

func readinessOSPackageVendor(vendorAdvisorySource, distro string) string {
	if vendor := packageidentity.LowerASCII(strings.TrimSpace(vendorAdvisorySource)); vendor != "" {
		return vendor
	}
	return packageidentity.LowerASCII(strings.TrimSpace(distro))
}

func readinessOSPackageVendorFromPackageID(packageID string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(packageID), string(packageidentity.EcosystemOS)+"://")
	if !ok {
		return ""
	}
	vendor, _, ok := strings.Cut(rest, "/")
	if !ok {
		return ""
	}
	vendor = packageidentity.LowerASCII(strings.TrimSpace(vendor))
	if vendor == "" || vendor == packageidentity.DefaultRegistry(packageidentity.EcosystemOS) {
		return ""
	}
	return vendor
}

func isDefaultOSRegistryPackageID(packageID string) bool {
	prefix := string(packageidentity.EcosystemOS) + "://" + packageidentity.DefaultRegistry(packageidentity.EcosystemOS) + "/"
	return strings.HasPrefix(strings.TrimSpace(packageID), prefix)
}

// validReadinessOSSourcePackageName mirrors the strict source-package rejection
// set enforced by reducer core.InstalledOSPackageSourceKey: trimmed, non-empty,
// and free of '/', '@', '?', '#', or unicode whitespace.
func validReadinessOSSourcePackageName(raw string) (string, bool) {
	source := strings.TrimSpace(raw)
	if source == "" || strings.ContainsAny(source, "/@?#") {
		return "", false
	}
	for _, r := range source {
		if unicode.IsSpace(r) {
			return "", false
		}
	}
	return source, true
}
