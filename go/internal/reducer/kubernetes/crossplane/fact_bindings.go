// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// CodeSatisfiedByBinding declares this package's verified reducer consumption
// of content_entity facts (#13821). Build-time metadata only.
var CodeSatisfiedByBinding = contract.Bind(contract.Binding{
	ID:         "crossplane/satisfied_by_code",
	FamilyID:   "code",
	ReducerDir: "go/internal/reducer/kubernetes/crossplane",
	Symbol:     "ExtractCrossplaneSatisfiedByEdgeRows",
	Kinds:      []string{"content_entity"},
})
