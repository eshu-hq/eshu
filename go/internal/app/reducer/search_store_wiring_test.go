// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
)

func TestSearchLeafStoresWireOverSQLDB(t *testing.T) {
	t.Parallel()

	database := postgres.SQLDB{}
	_ = search.NewEshuSearchDocumentStore(database)
	_ = search.NewEshuSearchDocumentPendingStore(database)
}
