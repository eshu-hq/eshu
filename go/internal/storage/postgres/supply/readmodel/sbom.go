// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var sbomComponentsSpec = tableSpec{
	table: TableSBOMComponents,
	keys:  []string{"scope_id", "document_id", "component_key"},
	columns: []column{
		{"scope_id", colText},
		{"document_id", colText},
		{"component_key", colText},
		{"generation_id", colText},
		{"fencing_token", colBigint},
		{"fact_id", colText},
		{"component_id", colText},
		{"purl", colText},
		{"package_name", colText},
		{"ecosystem", colText},
		{"version", colText},
		{"licenses", colTextArray},
		{"package_id", colText},
		{"cpe", colText},
		{"component_type", colText},
		{"dependency_scope", colText},
		{"supplier_name", colText},
		{"subject_digest", colText},
		{"repository_ids", colTextArray},
		{"workload_ids", colTextArray},
		{"observed_at", colTimestamp},
	},
}

// pruneSBOMDocumentsSQL removes, for each replaced document, the stored
// components the write no longer lists. A row is pruned only when the
// document's fence strictly outranks it under the generation-aware fencing
// rule upserts use (#12769), so a late retry of an older generation never
// deletes components a newer generation wrote, and a newer generation
// prunes an older generation's components whatever their lease token. The
// primary key (scope_id, document_id, component_key) serves both the
// document join and the keep-list anti-join.
var pruneSBOMDocumentsSQL = `
DELETE FROM sbom_components_current AS t
USING UNNEST($2::text[], $3::text[], $4::text[], $5::text[]) AS d(document_id, generation_id, fencing_token_raw, observed_at_raw)
WHERE t.scope_id = $1
  AND t.document_id = d.document_id
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($6::text[], $7::text[]) AS k(document_id, component_key)
      WHERE k.document_id = t.document_id
        AND k.component_key = t.component_key
  )
  AND ` + fenceWinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", false)

// ReplaceSBOMComponents applies one scope generation's SBOM components in a
// single transaction under the scope's sbom_components_current lock: it
// upserts every component under the fencing guard, removes tombstoned
// components under the same guard, and prunes each replaced document's
// components the write no longer lists. A write whose generation is no longer
// the scope's active generation changes nothing and reports Superseded.
// Retrying the same write converges to the same rows.
func (s *Store) ReplaceSBOMComponents(ctx context.Context, write SBOMComponentWrite) (WriteResult, error) {
	if err := requireIdentity(TableSBOMComponents, write.ScopeID, write.GenerationID); err != nil {
		return WriteResult{}, err
	}
	components, err := normalizeSBOMComponents(write.Components, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	deletions, err := sbomDeletionRows(write.Deletions, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	documents, err := normalizeSBOMDocuments(write.Documents, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	var table TableResult
	superseded, err := s.scopeTx(ctx, "supply_chain_read_models.replace_sbom_components", TableSBOMComponents,
		write.ScopeID, write.GenerationID, func(ctx context.Context, tx db.ExecQueryer) error {
			rows := make([][]string, len(components))
			for i, c := range components {
				rows[i] = sbomComponentRow(write, c)
			}
			upserted, err := execUpserts(ctx, tx, sbomComponentsSpec, rows)
			if err != nil {
				return err
			}
			table.Upserted = upserted
			table.StaleSkipped = int64(len(components)) - upserted
			if table.Deleted, err = execDeletes(ctx, tx, sbomComponentsSpec, write.ScopeID, deletions); err != nil {
				return err
			}
			table.Pruned, err = execSBOMPrune(ctx, tx, write.ScopeID, write.GenerationID, documents, components)
			return err
		})
	if err != nil {
		return WriteResult{}, err
	}
	if superseded {
		return WriteResult{Superseded: true, Tables: map[string]TableResult{
			TableSBOMComponents: {StaleSkipped: int64(len(components))},
		}}, nil
	}
	return WriteResult{Tables: map[string]TableResult{TableSBOMComponents: table}}, nil
}

func sbomComponentRow(write SBOMComponentWrite, c SBOMComponent) []string {
	return []string{
		write.ScopeID, c.DocumentID, c.ComponentKey,
		c.OrGeneration(write.GenerationID).GenerationID, formatToken(c.Token), c.FactID,
		c.ComponentID, c.PURL, c.PackageName,
		c.Ecosystem, c.Version, jsonStrings(c.Licenses),
		c.PackageID, c.CPE, c.ComponentType,
		c.DependencyScope, c.SupplierName, c.SubjectDigest,
		jsonStrings(c.RepositoryIDs), jsonStrings(c.WorkloadIDs), formatTime(c.ObservedAt),
	}
}

func sbomKey(documentID, componentKey string) string { return documentID + "\x00" + componentKey }

// normalizeSBOMComponents validates identity, deduplicates by (document_id,
// component_key) keeping the fencing winner (one statement must never update
// a key twice; an empty fence generation is generationID), and sorts by key
// so batches lock rows in a stable order.
func normalizeSBOMComponents(in []SBOMComponent, generationID string) ([]SBOMComponent, error) {
	byKey := make(map[string]SBOMComponent, len(in))
	for _, c := range in {
		c.DocumentID = strings.TrimSpace(c.DocumentID)
		c.ComponentKey = strings.TrimSpace(c.ComponentKey)
		if c.DocumentID == "" || c.ComponentKey == "" {
			return nil, fmt.Errorf("%s row requires document_id and component_key", TableSBOMComponents)
		}
		key := sbomKey(c.DocumentID, c.ComponentKey)
		if err := requireFence(TableSBOMComponents, key, c.Fence); err != nil {
			return nil, err
		}
		c.Fence = c.OrGeneration(generationID)
		if existing, ok := byKey[key]; ok && !fenceNewerOrEqual(c.Fence, existing.Fence) {
			continue
		}
		byKey[key] = c
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]SBOMComponent, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out, nil
}

func sbomDeletionRows(in []SBOMComponentDeletion, generationID string) ([][]string, error) {
	rows := make([][]string, 0, len(in))
	for _, d := range in {
		doc, key := strings.TrimSpace(d.DocumentID), strings.TrimSpace(d.ComponentKey)
		if doc == "" || key == "" {
			return nil, fmt.Errorf("%s deletion requires document_id and component_key", TableSBOMComponents)
		}
		if err := requireFence(TableSBOMComponents, sbomKey(doc, key), d.Fence); err != nil {
			return nil, err
		}
		rows = append(rows, append([]string{doc, key}, fenceCells(d.Fence, generationID)...))
	}
	return rows, nil
}

// normalizeSBOMDocuments deduplicates replaced documents keeping the highest
// fence (an empty fence generation is generationID), sorted by document_id.
func normalizeSBOMDocuments(in []SBOMDocumentReplace, generationID string) ([]SBOMDocumentReplace, error) {
	byID := make(map[string]SBOMDocumentReplace, len(in))
	for _, d := range in {
		d.DocumentID = strings.TrimSpace(d.DocumentID)
		if d.DocumentID == "" {
			return nil, fmt.Errorf("%s document replace requires document_id", TableSBOMComponents)
		}
		if err := requireFence(TableSBOMComponents, d.DocumentID, d.Fence); err != nil {
			return nil, err
		}
		d.Fence = d.OrGeneration(generationID)
		if existing, ok := byID[d.DocumentID]; ok && !fenceNewerOrEqual(d.Fence, existing.Fence) {
			continue
		}
		byID[d.DocumentID] = d
	}
	out := make([]SBOMDocumentReplace, 0, len(byID))
	for _, d := range byID {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DocumentID < out[j].DocumentID })
	return out, nil
}

func execSBOMPrune(ctx context.Context, exec db.Executor, scopeID, generationID string, documents []SBOMDocumentReplace, components []SBOMComponent) (int64, error) {
	if len(documents) == 0 {
		return 0, nil
	}
	docIDs := make([]string, len(documents))
	generations := make([]string, len(documents))
	tokens := make([]string, len(documents))
	observed := make([]string, len(documents))
	for i, d := range documents {
		cells := fenceCells(d.Fence, generationID)
		docIDs[i], generations[i], tokens[i], observed[i] = d.DocumentID, cells[0], cells[1], cells[2]
	}
	keepDocs := make([]string, len(components))
	keepKeys := make([]string, len(components))
	for i, c := range components {
		keepDocs[i], keepKeys[i] = c.DocumentID, c.ComponentKey
	}
	res, err := exec.ExecContext(ctx, pruneSBOMDocumentsSQL, scopeID,
		stringArray(docIDs), stringArray(generations), stringArray(tokens), stringArray(observed),
		stringArray(keepDocs), stringArray(keepKeys))
	if err != nil {
		return 0, fmt.Errorf("prune replaced %s documents: %w", TableSBOMComponents, err)
	}
	pruned, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read %s prune row count: %w", TableSBOMComponents, err)
	}
	return pruned, nil
}
