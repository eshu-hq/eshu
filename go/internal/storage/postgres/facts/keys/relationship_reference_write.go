// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// RefreshRelationshipReferenceCandidateKeys replaces the batch's sidecar rows.
func RefreshRelationshipReferenceCandidateKeys(
	ctx context.Context,
	database db.ExecQueryer,
	envelopes []facts.Envelope,
) error {
	if database == nil || len(envelopes) == 0 {
		return nil
	}

	factIDs := AcceptedFactIDs(envelopes)
	if len(factIDs) == 0 {
		return nil
	}
	if _, err := database.ExecContext(ctx, deleteRelationshipReferenceCandidateKeysSQL, array.StringArray(factIDs)); err != nil {
		return fmt.Errorf("delete relationship reference candidate keys: %w", err)
	}

	rows, err := RelationshipReferenceCandidateKeyRowsStrict(envelopes)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	for start := 0; start < len(rows); start += relationshipReferenceCandidateKeyBatchSize {
		end := start + relationshipReferenceCandidateKeyBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		if err := insertRelationshipReferenceCandidateKeyBatch(ctx, database, rows[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// RelationshipReferenceCandidateKeyRowsStrict derives every eligible row and
// propagates the first marshal failure.
func RelationshipReferenceCandidateKeyRowsStrict(envelopes []facts.Envelope) ([]RelationshipReferenceCandidateKeyRow, error) {
	if len(envelopes) == 0 {
		return nil, nil
	}
	rows := make([]RelationshipReferenceCandidateKeyRow, 0, len(envelopes))
	for _, envelope := range envelopes {
		row, ok, err := DeriveRelationshipReferenceCandidateKeyRow(envelope)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func insertRelationshipReferenceCandidateKeyBatch(
	ctx context.Context,
	database db.ExecQueryer,
	rows []RelationshipReferenceCandidateKeyRow,
) error {
	if len(rows) == 0 {
		return nil
	}
	args := make([]any, 0, len(rows)*columnsPerRelationshipReferenceCandidateKeyRow)
	var query strings.Builder
	query.WriteString(insertRelationshipReferenceCandidateKeyPrefix)
	for i, row := range rows {
		if i > 0 {
			query.WriteString(", ")
		}
		offset := i * columnsPerRelationshipReferenceCandidateKeyRow
		fmt.Fprintf(
			&query,
			"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
			offset+1, offset+2, offset+3, offset+4, offset+5, offset+6, offset+7, offset+8, offset+9,
			offset+10, offset+11, offset+12, offset+13, offset+14, offset+15, offset+16, offset+17, offset+18, offset+19,
			offset+20, offset+21,
		)
		args = append(args,
			row.FactID, row.ScopeID, row.GenerationID, row.SourceRepoID, row.ReferenceKey,
			row.KeysVersion, row.FactKind, row.ArtifactTypeNorm, row.PathNorm,
			row.ContentArgoCDKind, row.ContentSaltGitfs, row.FluxGitNonEmpty,
			row.SaltGitfsNonEmpty, row.CrossplanePackagesNonEmpty, row.CloudFormationNonEmpty,
			row.UMKindApplication, row.UMArtifactArgoCD, row.UMArgoCDApplications,
			row.UMArgoCDApplicationsets, row.UMFluxGitRepositories, array.StringArray(row.ReferenceTokens),
		)
	}
	query.WriteString(insertRelationshipReferenceCandidateKeySuffix)
	if _, err := database.ExecContext(ctx, query.String(), args...); err != nil {
		return fmt.Errorf("insert relationship reference candidate key batch (%d rows): %w", len(rows), err)
	}
	return nil
}

// AcceptedFactIDs returns deduplicated non-blank fact IDs from envelopes.
func AcceptedFactIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	seen := make(map[string]struct{}, len(envelopes))
	for _, envelope := range envelopes {
		if strings.TrimSpace(envelope.FactID) == "" {
			continue
		}
		if _, ok := seen[envelope.FactID]; ok {
			continue
		}
		seen[envelope.FactID] = struct{}{}
		ids = append(ids, envelope.FactID)
	}
	return ids
}

const deleteRelationshipReferenceCandidateKeysSQL = `
DELETE FROM relationship_reference_candidate_keys
WHERE fact_id = ANY($1::text[])
`

const insertRelationshipReferenceCandidateKeyPrefix = `
INSERT INTO relationship_reference_candidate_keys (
    fact_id, scope_id, generation_id, source_repo_id, reference_key,
    keys_version, fact_kind, artifact_type_norm, path_norm,
    content_argocd_kind, content_salt_gitfs, flux_git_nonempty,
    salt_gitfs_nonempty, crossplane_packages_nonempty, cloudformation_nonempty,
    um_kind_application, um_artifact_argocd, um_argocd_applications,
    um_argocd_applicationsets, um_flux_git_repositories, reference_tokens
) VALUES `

const insertRelationshipReferenceCandidateKeySuffix = `
ON CONFLICT (fact_id) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id,
    source_repo_id = EXCLUDED.source_repo_id,
    reference_key = EXCLUDED.reference_key,
    keys_version = EXCLUDED.keys_version,
    fact_kind = EXCLUDED.fact_kind,
    artifact_type_norm = EXCLUDED.artifact_type_norm,
    path_norm = EXCLUDED.path_norm,
    content_argocd_kind = EXCLUDED.content_argocd_kind,
    content_salt_gitfs = EXCLUDED.content_salt_gitfs,
    flux_git_nonempty = EXCLUDED.flux_git_nonempty,
    salt_gitfs_nonempty = EXCLUDED.salt_gitfs_nonempty,
    crossplane_packages_nonempty = EXCLUDED.crossplane_packages_nonempty,
    cloudformation_nonempty = EXCLUDED.cloudformation_nonempty,
    um_kind_application = EXCLUDED.um_kind_application,
    um_artifact_argocd = EXCLUDED.um_artifact_argocd,
    um_argocd_applications = EXCLUDED.um_argocd_applications,
    um_argocd_applicationsets = EXCLUDED.um_argocd_applicationsets,
    um_flux_git_repositories = EXCLUDED.um_flux_git_repositories,
    reference_tokens = EXCLUDED.reference_tokens
`
