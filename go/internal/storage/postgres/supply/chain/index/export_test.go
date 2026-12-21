// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	MatchVulnCatalogPackageIndexSQLForTest    = matchVulnCatalogPackageIndexSQL
	MatchVulnCatalogCPEIndexSQLForTest        = matchVulnCatalogCPEIndexSQL
	InvalidateAssetsByPackageKeysSQLForTest   = invalidateAssetsByPackageKeysSQL
	InvalidateAssetsByCPEKeysSQLForTest       = invalidateAssetsByCPEKeysSQL
	InvalidateAssetsByWinnersCVESQLForTest    = invalidateAssetsByWinnersCVESQL
	InvalidateAssetsBySupportsCVESQLForTest   = invalidateAssetsBySupportsCVESQL
	LoadAttachedDocumentIDsByDigestSQLForTest = loadAttachedDocumentIDsByDigestSQL
	LoadActiveSBOMComponentsByDocSQLForTest   = loadActiveSBOMComponentsByDocSQL
	CutoverPrereqsReadySQLForTest             = cutoverPrereqsReadySQL
	HasPendingStage2B1BackfillWorkSQLForTest  = hasPendingStage2B1BackfillWorkSQL
)

// LoadEffectiveAssetManifestStatusForTest exposes the internal
// refused-vs-fenced manifest load outcome for live PG18 verification.
func LoadEffectiveAssetManifestStatusForTest(
	ctx context.Context,
	s Store,
	scopeID, generationID string,
) (envelopes []facts.Envelope, refused, fenced bool, err error) {
	envs, status, err := s.loadEffectiveAssetManifestEnvelopes(ctx, scopeID, generationID)
	return envs, status == effectiveManifestRefused, status == effectiveManifestFenced, err
}
