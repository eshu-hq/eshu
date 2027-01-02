// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inheritance

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// CodeExtractRowsBinding declares this package's verified reducer consumption
// of content_entity facts (#13821). Build-time metadata only.
var CodeExtractRowsBinding = contract.Bind(contract.Binding{
	ID:         "inheritance/extract_rows_code",
	FamilyID:   "code",
	ReducerDir: "go/internal/reducer/code/inheritance",
	Symbol:     "ExtractRows",
	Kinds:      []string{"content_entity"},
})
