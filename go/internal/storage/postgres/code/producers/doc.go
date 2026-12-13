// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package producerstore finds the repository scopes that can define a code-call
// symbol key, from the key text and the manifests stored in content_files, so
// the definition loader scans only those scopes' file facts instead of the
// whole corpus (#7601, #7623).
//
// Two kinds of key name their producer. A package:<id>#<export> key is produced
// by the repositories whose package.json names the npm package, or, when <id>
// is a composer vendor/name (the PHP keys of #7601), whose composer.json names
// it; the two name spaces are disjoint, so each key reads one manifest kind. A
// scip-go gomod <import path> <symbol> key is produced by the repositories whose
// go.mod module path is the import path or one of its '/'-prefixes: the Go
// parser builds a definition's import path from its nearest go.mod module path
// plus the package directory, so the defining scope always stores such a go.mod.
// Split sorts keys by kind; every other key has no manifest to name its
// producer and keeps the corpus-wide scan in the caller.
//
// GoModuleName reads a go.mod the way the parser does (after the parser's own
// line-ending normalization, the first line of exactly two fields whose first is
// "module"), so the anchor and the import paths on definitions share one rule.
//
// Store runs the manifest reads over an injected db.Queryer, including
// ListActiveManifestOwnerDeclarations over InTreePackageManifestsQuery for
// in-tree package manifest ownership (package.json, pom.xml, composer.json,
// pyproject.toml, issue #12707). This package
// must not import the parent internal/storage/postgres package from non-test
// code (#6693).
//
// Both reads bind stored content to the generation that wrote it through the
// content_files generation tag (#7760): a row is clean only when its tag
// names a generation with activated_at set, and every other tag (NULL,
// dangling, empty, never-activated) reads as a NULL manifest that always
// joins the producer set, because a dropped candidate would let a
// same-named producer resolve alone and bypass the ambiguity rule. Scopes
// with no stored manifest resolve dirty through the shared ManifestLessLeg,
// since per-row tags cannot see row-less scopes: a generation that never
// activated keeps the scope dirty unless it is superseded or failed and the
// newest activated full generation started writing at or after it (#8243).
// WithInstruments counts every row each read sees by kind and tag outcome
// for the operator.
package producerstore
