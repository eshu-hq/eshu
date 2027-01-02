// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// CodeExtractSQLRelationshipRowsBinding declares this package's verified
// reducer consumption of content_entity facts (#13821). Build-time metadata only.
var CodeExtractSQLRelationshipRowsBinding = contract.Bind(contract.Binding{
	ID:         "relationship/extract_sql_rows_code",
	FamilyID:   "code",
	ReducerDir: "go/internal/reducer/code/sql/relationship",
	Symbol:     "ExtractSQLRelationshipRows",
	Kinds:      []string{"content_entity"},
})
