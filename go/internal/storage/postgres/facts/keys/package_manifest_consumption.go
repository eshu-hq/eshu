// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"fmt"
	"log"
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	packageManifestConsumptionKeyBatchSize     = 500
	columnsPerPackageManifestConsumptionKeyRow = 6
	// ColumnsPerPackageManifestConsumptionKeyRow is the batch INSERT column count.
	ColumnsPerPackageManifestConsumptionKeyRow = columnsPerPackageManifestConsumptionKeyRow
)

// SetPackageManifestConsumptionKeysWriterSQL sets the transaction-local sidecar marker.
const SetPackageManifestConsumptionKeysWriterSQL = `
SELECT set_config('eshu.package_manifest_consumption_keys_writer', 'sidecar', true)
`

// PackageManifestConsumptionKeyRow is one row written to package_manifest_consumption_keys.
type PackageManifestConsumptionKeyRow struct {
	FactID       string
	ScopeID      string
	GenerationID string
	RepositoryID string
	Ecosystem    string
	PackageName  string
}

// PackageManifestConsumptionKeyRows derives consumption key rows for envelopes.
func PackageManifestConsumptionKeyRows(envelopes []facts.Envelope) []PackageManifestConsumptionKeyRow {
	rows := make([]PackageManifestConsumptionKeyRow, 0, len(envelopes))
	for _, envelope := range envelopes {
		if !isPackageManifestConsumptionFact(envelope) {
			continue
		}
		payload := envelope.Payload
		keys := packageidentity.ManifestConsumptionKeys(packageidentity.ManifestKeyInput{
			PackageManager:    PackageManifestMetadataString(payload, "package_manager"),
			Names:             packageManifestDependencyNames(payload),
			SBTCrossVersion:   PackageManifestMetadataString(payload, "sbt_cross_version"),
			SBTBinaryArtifact: PackageManifestMetadataString(payload, "sbt_binary_artifact"),
		})
		for _, key := range keys {
			rows = append(rows, PackageManifestConsumptionKeyRow{
				FactID:       envelope.FactID,
				ScopeID:      envelope.ScopeID,
				GenerationID: envelope.GenerationID,
				RepositoryID: PackageManifestPayloadString(payload, "repo_id"),
				Ecosystem:    string(key.Ecosystem),
				PackageName:  key.PackageName,
			})
		}
	}
	return rows
}

func isPackageManifestConsumptionFact(envelope facts.Envelope) bool {
	if envelope.FactKind != "content_entity" || envelope.SourceRef.SourceSystem != "git" || envelope.IsTombstone {
		return false
	}
	payload := envelope.Payload
	if PackageManifestPayloadString(payload, "entity_type") != "Variable" ||
		PackageManifestMetadataString(payload, "config_kind") != "dependency" ||
		PackageManifestPayloadString(payload, "repo_id") == "" ||
		PackageManifestPayloadString(payload, "entity_name") == "" ||
		PackageManifestMetadataString(payload, "package_manager") == "" {
		return false
	}
	return PackageManifestMetadataString(payload, "lockfile_unsupported_feature") == "" &&
		!packageManifestMetadataBool(payload, "source_ambiguous") &&
		!IsCentralVersionDeclaration(payload)
}

// IsCentralVersionDeclaration reports whether a dependency fact payload is a
// central version pin, such as a NuGet PackageVersion item in
// Directory.Packages.props (#8824). A pin sets the version a project gets if
// it references the package; it does not prove any project does, so it is
// never package consumption. The flag is read top-level first, then from
// entity_metadata, ASCII-trimmed, and matches "true" case-insensitively.
// NotCentralVersionDeclarationSQL is the SQL form; the two classify every
// payload alike, which a table test and a live test pin on the same shapes.
// The reducer's isCentralVersionDeclaration (go/internal/reducer/packages/
// correlation) mirrors this rule without importing it and mirrors the table.
func IsCentralVersionDeclaration(payload map[string]any) bool {
	text := centralFlagText(payload, "central_version_declaration")
	if text == "" {
		metadata, _ := payload["entity_metadata"].(map[string]any)
		text = centralFlagText(metadata, "central_version_declaration")
	}
	return strings.EqualFold(text, "true")
}

// centralFlagText returns the flag as the SQL form reads it: null and a
// missing key are empty, and only ASCII blanks are trimmed (the set BTRIM
// takes in NotCentralVersionDeclarationSQL), with no special text for a
// literal "<nil>" and no Unicode-space trim. Matching the SQL rule exactly
// is what keeps the sidecar and the readiness count in agreement.
func centralFlagText(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	value, ok := payload[key]
	if !ok || value == nil {
		return ""
	}
	return strings.Trim(fmt.Sprint(value), " \t\n\r\f\v")
}

// NotCentralVersionDeclarationSQL is the SQL form of !IsCentralVersionDeclaration
// over a jsonb column named payload: true unless the fact is a central version
// pin. A missing flag, null, empty string, or any value other than "true"
// (trimmed, any case) keeps the row, so the COALESCE never lets a NULL drop a
// real dependency. Readiness splices it into the repository-anchored
// package.consumption count; the package-anchored count reads
// package_manifest_consumption_keys, which never holds a pin because
// PackageManifestConsumptionKeyRows skips it.
const NotCentralVersionDeclarationSQL = `COALESCE(LOWER(COALESCE(
        NULLIF(BTRIM(payload->>'central_version_declaration', E' \t\n\r\f\v'), ''),
        BTRIM(payload->'entity_metadata'->>'central_version_declaration', E' \t\n\r\f\v'))), '') <> 'true'`

func packageManifestDependencyNames(payload map[string]any) []string {
	name := PackageManifestPayloadString(payload, "entity_name")
	namespace := PackageManifestMetadataString(payload, "namespace")
	if namespace == "" || name == "" {
		return []string{name}
	}
	return []string{name, strings.TrimSpace(namespace) + "/" + strings.TrimSpace(name)}
}

// PackageManifestMetadataString reads key from payload or payload["entity_metadata"].
func PackageManifestMetadataString(payload map[string]any, key string) string {
	if value := PackageManifestPayloadString(payload, key); value != "" {
		return value
	}
	metadata, _ := payload["entity_metadata"].(map[string]any)
	return PackageManifestPayloadString(metadata, key)
}

func packageManifestMetadataBool(payload map[string]any, key string) bool {
	return strings.EqualFold(PackageManifestMetadataString(payload, key), "true")
}

// PackageManifestPayloadString reads a trimmed non-nil scalar string from payload.
func PackageManifestPayloadString(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	value := payload[key]
	if value == nil {
		return ""
	}
	valueString := strings.TrimSpace(fmt.Sprint(value))
	if valueString == "<nil>" {
		return ""
	}
	return valueString
}

// RefreshPackageManifestConsumptionKeys replaces sidecar keys for envelopes.
func RefreshPackageManifestConsumptionKeys(ctx context.Context, database db.ExecQueryer, envelopes []facts.Envelope) error {
	_, err := WritePackageManifestConsumptionKeys(ctx, database, envelopes)
	return err
}

// WritePackageManifestConsumptionKeys replaces the sidecar keys of envelopes
// and returns, by ecosystem, how many manifest facts it keyed under a package
// name that holds non-ASCII letters (#9584). The ingester records that count;
// the backfill rebuild discards it so a rebuilt scope is not counted twice.
func WritePackageManifestConsumptionKeys(ctx context.Context, database db.ExecQueryer, envelopes []facts.Envelope) (map[string]int64, error) {
	if database == nil || len(envelopes) == 0 {
		return nil, nil
	}
	factIDs := AcceptedFactIDs(envelopes)
	if len(factIDs) == 0 {
		return nil, nil
	}
	if _, err := database.ExecContext(ctx, deletePackageManifestConsumptionKeysSQL, array.StringArray(factIDs)); err != nil {
		return nil, fmt.Errorf("delete package manifest consumption keys: %w", err)
	}
	rows := PackageManifestConsumptionKeyRows(envelopes)
	for start := 0; start < len(rows); start += packageManifestConsumptionKeyBatchSize {
		end := min(start+packageManifestConsumptionKeyBatchSize, len(rows))
		if err := insertPackageManifestConsumptionKeyBatch(ctx, database, rows[start:end]); err != nil {
			return nil, err
		}
	}
	return packageManifestNonASCIINameCounts(rows), nil
}

// packageManifestNonASCIINameCounts counts, by ecosystem, the distinct manifest
// facts that hold at least one key whose package name has a non-ASCII byte.
// LowerASCII keeps such letters as written, so every key of a non-ASCII name
// carries them and one key is enough to classify the fact. The ecosystem is
// the normalized key ecosystem, a closed set, so the metric label is bounded.
func packageManifestNonASCIINameCounts(rows []PackageManifestConsumptionKeyRow) map[string]int64 {
	var counts map[string]int64
	var counted map[string]struct{}
	for _, row := range rows {
		if !packageidentity.ContainsNonASCII(row.PackageName) {
			continue
		}
		if counts == nil {
			counts = make(map[string]int64)
			counted = make(map[string]struct{})
		}
		if _, ok := counted[row.FactID]; ok {
			continue
		}
		counted[row.FactID] = struct{}{}
		counts[row.Ecosystem]++
	}
	return counts
}

// RecordPackageManifestNonASCIINames adds counts to
// eshu_dp_package_manifest_non_ascii_names_total and writes one log line per
// ecosystem, so an operator can see how many manifest rows the #9584
// ASCII-only fold keeps apart from an ASCII package name, and in which scope.
func RecordPackageManifestNonASCIINames(ctx context.Context, instruments *telemetry.Instruments, scopeID, generationID string, counts map[string]int64) {
	for ecosystem, count := range counts {
		if count <= 0 {
			continue
		}
		if instruments != nil && instruments.PackageManifestNonASCIINames != nil {
			instruments.PackageManifestNonASCIINames.Add(ctx, count, metric.WithAttributes(
				attribute.String(telemetry.MetricDimensionEcosystem, ecosystem)))
		}
		log.Printf("event_name=package_manifest_consumption_keys.non_ascii_names %s=%q %s=%q ecosystem=%q rows=%d",
			telemetry.LogKeyScopeID, scopeID, telemetry.LogKeyGenerationID, generationID, ecosystem, count)
	}
}

func insertPackageManifestConsumptionKeyBatch(ctx context.Context, database db.ExecQueryer, rows []PackageManifestConsumptionKeyRow) error {
	if len(rows) == 0 {
		return nil
	}
	args := make([]any, 0, len(rows)*columnsPerPackageManifestConsumptionKeyRow)
	var values strings.Builder
	values.WriteString(insertPackageManifestConsumptionKeyPrefix)
	for index, row := range rows {
		if index > 0 {
			values.WriteString(", ")
		}
		offset := index * columnsPerPackageManifestConsumptionKeyRow
		fmt.Fprintf(&values, "($%d, $%d, $%d, $%d, $%d, $%d)", offset+1, offset+2, offset+3, offset+4, offset+5, offset+6)
		args = append(args, row.FactID, row.ScopeID, row.GenerationID, row.RepositoryID, row.Ecosystem, row.PackageName)
	}
	values.WriteString(insertPackageManifestConsumptionKeySuffix)
	if _, err := database.ExecContext(ctx, values.String(), args...); err != nil {
		return fmt.Errorf("insert package manifest consumption key batch (%d rows): %w", len(rows), err)
	}
	return nil
}

const deletePackageManifestConsumptionKeysSQL = `
DELETE FROM package_manifest_consumption_keys
WHERE fact_id = ANY($1::text[])
`

const insertPackageManifestConsumptionKeyPrefix = `
INSERT INTO package_manifest_consumption_keys (
    fact_id, scope_id, generation_id, repository_id, ecosystem, package_name
) VALUES `

const insertPackageManifestConsumptionKeySuffix = `
ON CONFLICT (fact_id, ecosystem, package_name) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id,
    repository_id = EXCLUDED.repository_id
`
