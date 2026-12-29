// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"context"
	"strings"
	"testing"
	"time"

	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"

	contentpkg "github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// TestContentWriterReapsStaleLineKeyedDependencyIDForFivefivezerosevenFormats
// extends TestContentWriterReapsStaleLineKeyedDependencyIDOnSectionKeyedMigration
// (#5357's migration reap proof) to #5507's remaining formats. It is the same
// id-churn shape: a repo's pom.xml/Cargo.toml dependency was ingested under
// the pre-#5507 line-keyed contentpkg.CanonicalEntityID; this Write() call
// represents the first re-ingest after the fix lands, so its fresh set
// carries only the new contentpkg.CanonicalEntityIDWithMetadata id — the old
// line-keyed id is absent from this call entirely, exactly how a real
// re-sync observes it. This is a ONE-TIME identity migration: no schema or
// generation-epoch bump is required, because the reap this test exercises
// already anti-joins on entity_id per path regardless of why the id changed
// — the same generic mechanism #5357 relied on, itself the same mechanism
// #5329's line_number fix relied on before that. See
// this package's content_writer_reap.go for
// the completeness invariant reaping depends on.
//
// The maven row exercises the discriminator path specifically (classifier),
// proving the migration reap still works once a package-manager-specific
// discriminator is folded into the id, not only for the discriminator-less
// (section, name) formats.
func TestContentWriterReapsStaleLineKeyedDependencyIDForFivefivezerosevenFormats(t *testing.T) {
	t.Parallel()

	db := &pgfake.ExecQueryer{Routes: contentFakeRoutes(), FallbackRoutes: contentFakeFallbackRoutes()}
	writer := NewContentWriter(withTransactions(db))
	writer.Now = func() time.Time { return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC) }

	const repoID = "repository:r_12345678"

	// Pre-#5507 line-keyed ids this repo's manifests were stored under before
	// the migration. Neither is part of this Write() call's fresh set — a
	// real re-sync never re-mints the old scheme.
	staleCargoID := contentpkg.CanonicalEntityID(repoID, "Cargo.toml", "Variable", "serde", 8)
	staleMavenID := contentpkg.CanonicalEntityID(repoID, "pom.xml", "Variable", "io.netty:netty-tcnative-boringssl-static", 10)

	// The fresh ids this Write() call actually upserts for the same logical
	// dependencies under the #5507 scheme.
	freshCargoMetadata := map[string]any{
		"section":         "dependencies",
		"config_kind":     "dependency",
		"package_manager": "cargo",
		"manifest_name":   "serde",
	}
	freshCargoID := contentpkg.CanonicalEntityIDWithMetadata(repoID, "Cargo.toml", "Variable", "serde", 8, freshCargoMetadata)

	freshMavenMetadata := map[string]any{
		"section":               "dependencies",
		"config_kind":           "dependency",
		"package_manager":       "maven",
		"dependency_classifier": "linux-x86_64",
	}
	freshMavenID := contentpkg.CanonicalEntityIDWithMetadata(
		repoID, "pom.xml", "Variable", "io.netty:netty-tcnative-boringssl-static", 10, freshMavenMetadata,
	)

	entities := []contentpkg.EntityRecord{
		{
			EntityID:   freshCargoID,
			Path:       "Cargo.toml",
			EntityType: "Variable",
			EntityName: "serde",
			StartLine:  8,
			Metadata:   freshCargoMetadata,
		},
		{
			EntityID:   freshMavenID,
			Path:       "pom.xml",
			EntityType: "Variable",
			EntityName: "io.netty:netty-tcnative-boringssl-static",
			StartLine:  10,
			Metadata:   freshMavenMetadata,
		},
	}

	mat := contentpkg.Materialization{
		RepoID:       repoID,
		ScopeID:      "test-scope",
		GenerationID: "test-gen",
		Entities:     entities,
	}

	if _, err := writer.Write(context.Background(), mat); err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}

	reapQuery, reapArgs := findReapExec(t, db)
	if !strings.Contains(reapQuery, "DELETE FROM content_entities") {
		t.Fatalf("reap query = %q, want a DELETE FROM content_entities", reapQuery)
	}

	paths, ok := reapArgs[1].(array.StringArray)
	if !ok {
		t.Fatalf("reap path arg type = %T, want array.StringArray", reapArgs[1])
	}
	if len(paths) != 2 {
		t.Fatalf("reap paths = %v, want both Cargo.toml and pom.xml", []string(paths))
	}

	freshIDs, ok := reapArgs[2].(array.StringArray)
	if !ok {
		t.Fatalf("reap fresh-id arg type = %T, want array.StringArray", reapArgs[2])
	}

	mustContain(t, freshIDs, freshCargoID)
	mustContain(t, freshIDs, freshMavenID)

	// The stale line-keyed ids are NOT in the fresh set — proving that if a
	// row for either still exists in content_entities from before this
	// migration, this anti-join correctly reaps it (entity_id <> ALL(freshIDs)
	// is true for both).
	mustNotContain(t, freshIDs, staleCargoID)
	mustNotContain(t, freshIDs, staleMavenID)

	if freshCargoID == staleCargoID {
		t.Fatalf("fresh cargo id (%q) unexpectedly equals the stale line-keyed id; the migration did not change the identity", freshCargoID)
	}
	if freshMavenID == staleMavenID {
		t.Fatalf("fresh maven id (%q) unexpectedly equals the stale line-keyed id; the migration did not change the identity", freshMavenID)
	}
}

// TestContentWriterReapsStaleLineKeyedDependencyIDForSbt proves the
// specific old-id/new-id pair for the #8962 sbt migration: a build.sbt
// dependency ingested under the pre-#8962 line-keyed
// contentpkg.CanonicalEntityID is absent from the first post-fix Write() call's
// fresh set, so the generic per-path anti-join reaps it. The fresh id carries
// the sbt discriminator (declared revision plus cross-version label),
// proving the migration reap works for the discriminated sbt scheme. No
// live database is needed: pgfake.ExecQueryer captures the reap statement.
func TestContentWriterReapsStaleLineKeyedDependencyIDForSbt(t *testing.T) {
	t.Parallel()

	db := &pgfake.ExecQueryer{Routes: contentFakeRoutes(), FallbackRoutes: contentFakeFallbackRoutes()}
	writer := NewContentWriter(withTransactions(db))
	writer.Now = func() time.Time { return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC) }

	const repoID = "repository:r_12345678"

	staleSbtID := contentpkg.CanonicalEntityID(repoID, "build.sbt", "Variable", "org.typelevel:cats-core", 3)

	freshSbtMetadata := map[string]any{
		"section":           "libraryDependencies",
		"config_kind":       "dependency",
		"package_manager":   "sbt",
		"value":             "2.10.0",
		"sbt_cross_version": "binary",
	}
	freshSbtID := contentpkg.CanonicalEntityIDWithMetadata(
		repoID, "build.sbt", "Variable", "org.typelevel:cats-core", 3, freshSbtMetadata,
	)

	// Pin discriminator carriage in the reap context: the fresh id must
	// differ from the id minted with the discriminator components (value,
	// sbt_cross_version) stripped, proving the fresh set carries the
	// discriminated scheme and not a collapsed one.
	strippedSbtMetadata := map[string]any{
		"section":         "libraryDependencies",
		"config_kind":     "dependency",
		"package_manager": "sbt",
	}
	strippedSbtID := contentpkg.CanonicalEntityIDWithMetadata(
		repoID, "build.sbt", "Variable", "org.typelevel:cats-core", 3, strippedSbtMetadata,
	)
	if freshSbtID == strippedSbtID {
		t.Fatalf("fresh sbt id (%q) equals the discriminator-stripped id; the reap fresh set does not pin discriminator carriage", freshSbtID)
	}

	entities := []contentpkg.EntityRecord{
		{
			EntityID:   freshSbtID,
			Path:       "build.sbt",
			EntityType: "Variable",
			EntityName: "org.typelevel:cats-core",
			StartLine:  3,
			Metadata:   freshSbtMetadata,
		},
	}

	mat := contentpkg.Materialization{
		RepoID:       repoID,
		ScopeID:      "test-scope",
		GenerationID: "test-gen",
		Entities:     entities,
	}

	if _, err := writer.Write(context.Background(), mat); err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}

	reapQuery, reapArgs := findReapExec(t, db)
	if !strings.Contains(reapQuery, "DELETE FROM content_entities") {
		t.Fatalf("reap query = %q, want a DELETE FROM content_entities", reapQuery)
	}

	paths, ok := reapArgs[1].(array.StringArray)
	if !ok {
		t.Fatalf("reap path arg type = %T, want array.StringArray", reapArgs[1])
	}
	if len(paths) != 1 || paths[0] != "build.sbt" {
		t.Fatalf("reap paths = %v, want [build.sbt]", []string(paths))
	}

	freshIDs, ok := reapArgs[2].(array.StringArray)
	if !ok {
		t.Fatalf("reap fresh-id arg type = %T, want array.StringArray", reapArgs[2])
	}

	mustContain(t, freshIDs, freshSbtID)
	mustNotContain(t, freshIDs, staleSbtID)

	if freshSbtID == staleSbtID {
		t.Fatalf("fresh sbt id (%q) unexpectedly equals the stale line-keyed id; the migration did not change the identity", freshSbtID)
	}
}
