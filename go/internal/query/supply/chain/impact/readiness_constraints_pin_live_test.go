// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9073 disposable PostgreSQL proof that pip constraints rows flagged central_version_declaration (url/vcs/path rows, #8821) never surface as dependency_source unsupported targets, so a constraints-only repository reads no gap, while an unflagged url row still does; reads ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DISPOSABLE ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestReadinessExcludesConstraintsPinsFromGapLive is the #9073 accuracy proof
// for the package_dependency_gap_active arm. A pip constraints direct-URL row
// carries config_kind url_dependency with central_version_declaration (#8821):
// it limits the version a package gets if something else installs it and never
// declares the dependency, exactly like the NuGet central PackageVersion pin
// (#8824). The gap CTE must drop it the way the package.consumption count
// already does, or a constraints-only repository reads unsupported.
func TestReadinessExcludesConstraintsPinsFromGapLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN"))
	var optIn string
	if dsn != "" {
		if os.Getenv("ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN is set without ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DISPOSABLE=1")
		}
		optIn = os.Getenv("ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DISPOSABLE")
	} else {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
		optIn = os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	}
	if dsn == "" {
		t.Skip("set ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN or ESHU_POSTGRES_DSN to run the constraints gap proof")
	}
	// Disposable database (#9299): the lane's public-qualified SECURITY
	// DEFINER bodies cannot install into an isolated schema.
	ctx, db := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, optIn, 5*time.Minute, func(ctx context.Context, db *sql.DB) error {
		return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
	})
	// A constraints-only repository: one url row flagged central_version_declaration.
	seedReadinessManifestScope(t, ctx, db, "constraints-pin-only", "repository:constraints-pin-only")
	seedReadinessConstraintsURLRow(t, ctx, db, "constraints-pin-only", "repository:constraints-pin-only", "direct-url", true)
	// Control: the same url row without the flag is a real gap.
	seedReadinessManifestScope(t, ctx, db, "url-gap", "repository:url-gap")
	seedReadinessConstraintsURLRow(t, ctx, db, "url-gap", "repository:url-gap", "direct-url", false)
	store := NewPostgresReadinessStore(db)
	gapReasons := func(query ReadinessQuery) map[string]int {
		t.Helper()
		snapshot, err := store.ReadSupplyChainImpactReadiness(ctx, query)
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(%+v): %v", query, err)
		}
		reasons := map[string]int{}
		for _, target := range snapshot.UnsupportedTargets {
			if target.TargetKind == packet.UnsupportedTargetKindDependencySource {
				reasons[target.Reason] += target.Count
			}
		}
		return reasons
	}
	if got := gapReasons(ReadinessQuery{RepositoryID: "repository:constraints-pin-only"}); len(got) != 0 {
		t.Fatalf("constraints-pin-only dependency_source targets = %v, want none (the flagged url row is policy, not a gap)", got)
	}
	if got, want := gapReasons(ReadinessQuery{RepositoryID: "repository:url-gap"}), map[string]int{"url_dependency_unsupported": 1}; !equalGapReasons(got, want) {
		t.Fatalf("unflagged dependency_source targets = %v, want %v (an unflagged url row is still a real gap)", got, want)
	}
}

func equalGapReasons(got, want map[string]int) bool {
	if len(got) != len(want) {
		return false
	}
	for reason, count := range want {
		if got[reason] != count {
			return false
		}
	}
	return true
}

// seedReadinessConstraintsURLRow writes one pip-constraints-shaped direct-URL
// row into the scope seedReadinessManifestScope created for suffix: the kind
// survives as url_dependency while the value and source are dropped (#8821),
// and flagged rows carry central_version_declaration, the policy marker every
// constraints row carries.
func seedReadinessConstraintsURLRow(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	suffix, repositoryID, name string,
	flagged bool,
) {
	t.Helper()
	flag := ""
	if flagged {
		flag = `, 'central_version_declaration', true`
	}
	scopeID := "readiness-consumption-" + suffix
	factID := scopeID + "-constraint-" + name
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at,
     is_tombstone, payload, domain_family)
VALUES ($1, $2, $3, 'content_entity', $1, 'git', $1,
        clock_timestamp(), clock_timestamp(), FALSE,
        jsonb_build_object(
            'repo_id', $4::text,
            'entity_type', 'Variable',
            'entity_name', $5::text,
            'entity_metadata', jsonb_build_object(
                'config_kind', 'url_dependency', 'package_manager', 'pypi'`+flag+`)), fact_domain_family('content_entity'))`,
		factID, scopeID, scopeID+"-gen", repositoryID, name); err != nil {
		t.Fatalf("seed constraints url row %s: %v", factID, err)
	}
}
