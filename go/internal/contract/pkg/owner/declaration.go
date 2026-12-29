// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package owner

// OwnerDeclaration records one repository's in-tree manifest declaration of a
// package it owns.
type OwnerDeclaration struct {
	RepoID       string
	Ecosystem    string
	PackageName  string
	RelativePath string
}
