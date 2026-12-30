// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reconciliation

import (
	"errors"
	"time"
)

// ErrTransactionRequired reports a Store built over a database handle that
// cannot open a transaction. The scope advisory lock, active-generation check,
// batch upserts, and superseded-generation prune must execute atomically.
var ErrTransactionRequired = errors.New("security alert reconciliation store requires a transactional database")

// Row represents one scalar projection row in
// security_alert_reconciliations_current.
type Row struct {
	ScopeID                 string
	GenerationID            string
	FactID                  string
	Provider                string
	ProviderAlertID         string
	ProviderAlertNumber     string
	ProviderRepositoryID    string
	PayloadScopeID          string
	RepositoryID            string
	PackageID               string
	ProviderState           string
	ReconciliationStatus    string
	SourceFreshness         string
	CollectionCoverageState string
	CVEIDs                  []string
	GHSAIDs                 []string
	ObservedAt              time.Time
	IngestedAt              time.Time
}

// WriteResult summarizes one UpsertGenerationRows pass across all touched
// scopes.
type WriteResult struct {
	Upserted         int64
	PrunedSuperseded int64
	SupersededScopes int
}
