// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
)

func TestSearchMaintenanceStoresWireOverSQLDB(t *testing.T) {
	t.Parallel()

	database := postgres.SQLDB{}
	_ = search.NewEshuSearchDocumentPendingStore(database)
	_ = search.NewEshuSearchVectorScopeStateStore(database)
}
