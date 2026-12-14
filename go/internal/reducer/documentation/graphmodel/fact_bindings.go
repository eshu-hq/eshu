// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// DocumentationLinkEdgeRowsBinding declares this package's verified reducer
// consumption of documentation_link facts: LinkEdgeRows turns repository
// links into DOCUMENTS_REPO rows (#12263). Build-time metadata only.
var DocumentationLinkEdgeRowsBinding = contract.Bind(contract.Binding{
	ID:         "graphmodel/graphmodel_link_edge_rows",
	FamilyID:   "documentation",
	ReducerDir: "go/internal/reducer/documentation/graphmodel",
	Symbol:     "LinkEdgeRows",
	Kinds:      []string{"documentation_link"},
})
