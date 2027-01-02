// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// CodeBuildCodeImportRepoDependencyIntentsBinding declares this package's verified reducer consumption of
// code kinds (issue #6629). Build-time metadata only.
var CodeBuildCodeImportRepoDependencyIntentsBinding = contract.Bind(contract.Binding{
	ID: "dependency/reducer_build_code_import_repo_intents", FamilyID: "code",
	ReducerDir: "go/internal/reducer/code/dependency", Symbol: "BuildCodeImportRepoDependencyIntents",
	Kinds: []string{"file", "repository"},
})

// CodeExtractRationaleEdgeRowsBinding declares this package's verified reducer consumption of
// content_entity facts for rationale EXPLAINS edge materialization. Build-time metadata only.
var CodeExtractRationaleEdgeRowsBinding = contract.Bind(contract.Binding{
	ID: "dependency/reducer_extract_rationale_edge_rows", FamilyID: "code",
	ReducerDir: "go/internal/reducer/code/dependency", Symbol: "ExtractRationaleEdgeRows",
	Kinds: []string{"content_entity"},
})

// DocumentationHandleBinding declares this package's verified reducer consumption of
// documentation kinds (issue #6629). Build-time metadata only.
var DocumentationHandleBinding = contract.Bind(contract.Binding{
	ID: "dependency/reducer_handle_documentation", FamilyID: "documentation",
	ReducerDir: "go/internal/reducer/code/dependency", Symbol: "Handle",
	Kinds: []string{"documentation_document", "documentation_entity_mention"},
})

// ReducerDerivedSharedProjectionRowRepoIDBinding declares this package's verified reducer consumption of
// reducer_derived kinds (issue #6629). Build-time metadata only. The anchor
// was the shared-projection row-repo helper; once that helper retired to
// [sharedintent.RowRepoID] (#6626 tail bucket 2) the anchor moved to the
// owner-index builder that consumes both decision sets.
var ReducerDerivedSharedProjectionRowRepoIDBinding = contract.Bind(contract.Binding{
	ID: "dependency/reducer_shared_projection_row_repo_i_d", FamilyID: "reducer_derived",
	ReducerDir: "go/internal/reducer/code/dependency", Symbol: "buildCodeImportOwnerIndex",
	Kinds: []string{"reducer_package_ownership_correlation", "reducer_package_publication_correlation"},
})

// SubmoduleHandleBinding declares this package's verified reducer consumption of
// submodule kinds (issue #6629). Build-time metadata only.
var SubmoduleHandleBinding = contract.Bind(contract.Binding{
	ID: "dependency/reducer_handle_submodule", FamilyID: "submodule",
	ReducerDir: "go/internal/reducer/code/dependency", Symbol: "Handle",
	Kinds: []string{"submodule.pin"},
})
