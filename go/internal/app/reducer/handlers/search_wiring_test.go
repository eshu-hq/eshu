// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/search/documents"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
)

func TestSearchHandlerStoresWireOverSQLDB(t *testing.T) {
	t.Parallel()

	database := postgres.SQLDB{}
	var _ documents.SearchDocumentSourceLoader = search.NewEshuSearchDocumentSourceLoader(database)
	_ = search.NewEshuSearchDocumentProjectionStateStore(database)
}
