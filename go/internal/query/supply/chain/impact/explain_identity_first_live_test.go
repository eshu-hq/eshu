// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11370 disposable PostgreSQL 18 proof of the identity-first ungranted explain: the legacy fact-table statement and the identity-first statement return byte-identical rows for a finding id with a package, a repository or a subject digest and no CVE or advisory (hit by fact id of a winner and of a lower copy, by canonical key, by payload finding id, miss), and stripping the authority probe, the identity_keys authority probe, the finding-id arm or the canonical-key-of-the-named-fact arm from the identity-first statement each diverges on the same corpus; at the 144,000-support plan corpus the plan reaches supports only through the primary key, the finding index and the migration 370 canonical-key btree with the identity as every Index Cond, and dropping that index is rejected by the same checker
//eshu:readiness:env ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE ESHU_GROUPED_INVENTORY_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// identityFirstCopies are the fixture copies the identity matrix names, with the
// payload finding id and package of each.
var identityFirstCopies = []struct{ fact, finding, pkg string }{
	{"fact:d1:k1:a", "finding:decide:d1:k1", "pkg:npm/k1@1.0.0"},
	{"fact:d2:k7:b", "finding:decide:d2:k7", "pkg:npm/k7@1.0.0"},
	{"fact:d6:k13:b", "finding:decide:d6:k13", "pkg:npm/k13@1.0.0"},
	// The lower-ranked copy of k13: by fact id, legacy answers the k13:b
	// winner through the canonical key of the named fact (arm 4); without
	// that arm the read sees only k13:a and answers it.
	{"fact:d6:k13:a", "finding:decide:d6:k13", "pkg:npm/k13@1.0.0"},
	// Stale-generation copies only: not found with the authority probe,
	// found without it, so the seeded violation below must diverge here.
	{"fact:d5:k12:stale", "finding:decide:d5:k12", "pkg:npm/k12@1.0.0"},
	// The stale copy of k1, whose other copy k1:a is authorized: legacy
	// resolves no canonical key from an unauthorized fact and finds nothing,
	// so an identity_keys that skips the authority probe finds k1:a instead.
	{"fact:d1:k1:stale", "finding:decide:d1:k1", "pkg:npm/k1@1.0.0"},
}

// identityFirstRequests are the finding-id-only calls the identity-first
// statement owns: hit by fact id, by canonical key and by payload finding id
// (arm 2: every copy of k13 carries finding:decide:d6:k13), and a miss, each
// with a package, a repository and a subject digest. The canonical keys come
// from the supports the backfill derived, exactly as the store reads them.
func identityFirstRequests(canonicalKeys map[string]string) []packet.ExplanationFilter {
	var requests []packet.ExplanationFilter
	for _, copy := range identityFirstCopies {
		for _, identity := range []string{copy.fact, canonicalKeys[copy.fact], copy.finding, "finding:decide:no-such-identity"} {
			requests = append(requests,
				packet.ExplanationFilter{FindingID: identity, PackageID: copy.pkg},
				packet.ExplanationFilter{FindingID: identity, RepositoryID: decideRepository},
				packet.ExplanationFilter{FindingID: identity, SubjectDigest: "sha256:decide-1"},
			)
		}
	}
	return requests
}

// identityFirstRows runs one explain statement and returns its rows in a
// comparable form: finding id, source confidence, and the raw payload bytes.
func identityFirstRows(t *testing.T, ctx context.Context, database *sql.DB, statement string, filter packet.ExplanationFilter) []string {
	t.Helper()
	args := supplyChainImpactExplanationQueryArgs(ctx, filter, time.Now)
	rows, err := database.QueryContext(ctx, statement, args...)
	if err != nil {
		t.Fatalf("explain %v: %v", filter, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var findingID, confidence string
		var payload []byte
		if err := rows.Scan(&findingID, &confidence, &payload); err != nil {
			t.Fatalf("scan %v: %v", filter, err)
		}
		out = append(out, findingID+"|"+confidence+"|"+string(payload))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows %v: %v", filter, err)
	}
	return out
}

// TestExplainIdentityFirstEqualsLegacyLive holds the identity-first statement
// to the legacy statement, row for row, over the identity matrix. Seeded
// violations (no authority probe, arm 2 or arm 4 replaced with FALSE, and
// identity_keys without its authority lateral) must each diverge on the same
// corpus, so a rewrite that drops one fails here instead of in production.
func TestExplainIdentityFirstEqualsLegacyLive(t *testing.T) {
	ctx, database := openSupportsEqualityDatabaseWith(t, seedDecideFirstFixtures)
	legacy := supplyChainImpactReadModeSQL(ExplainFindingQuery, false)
	canonicalKeys := map[string]string{}
	for _, copy := range identityFirstCopies {
		var key string
		if err := database.QueryRowContext(ctx, `SELECT canonical_key FROM supply_chain_impact_finding_supports WHERE fact_id = $1`, copy.fact).Scan(&key); err != nil {
			t.Fatalf("canonical key of %s: %v", copy.fact, err)
		}
		canonicalKeys[copy.fact] = key
	}
	requests := identityFirstRequests(canonicalKeys)

	compare := func(statement string) (mismatches []string, found, notFound int) {
		for _, request := range requests {
			want := identityFirstRows(t, ctx, database, legacy, request)
			got := identityFirstRows(t, ctx, database, statement, request)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				mismatches = append(mismatches, fmt.Sprintf("%+v\n  legacy:   %q\n  identity: %q", request, want, got))
			}
			if len(want) == 0 {
				notFound++
			} else {
				found++
			}
		}
		return mismatches, found, notFound
	}

	t.Run("byte identical", func(t *testing.T) {
		start := time.Now()
		mismatches, found, notFound := compare(ExplainFindingIdentityFirstQuery)
		t.Logf("compared %d requests in %s: %d found, %d not found", len(requests), time.Since(start).Round(time.Millisecond), found, notFound)
		if len(mismatches) > 0 {
			t.Fatalf("%d of %d requests differ from legacy:\n%s", len(mismatches), len(requests), strings.Join(mismatches, "\n"))
		}
		if found == 0 || notFound == 0 {
			t.Fatalf("matrix is vacuous: found %d, not found %d; it needs both", found, notFound)
		}
	})

	// Each seeded violation breaks one part of the statement; the matrix must
	// diverge from legacy on every one, so a rewrite that loses that part fails
	// here instead of in production. want names how many exact replacements the
	// violation makes, so a renamed fragment cannot turn it into a no-op.
	identityKeysHead := "identity_keys AS (\n  SELECT fact.canonical_key\n  FROM supply_chain_impact_finding_supports AS fact\n"
	for name, violation := range map[string]struct {
		edits []string // old, new pairs
		want  int
	}{
		"no authority probe": {[]string{
			"AND scope.active_generation_id = fact.generation_id\n", "AND TRUE\n",
			"AND generation.status = 'active'\n", "AND TRUE\n",
		}, -1},
		"arm 2 (finding id) is FALSE": {[]string{
			"AND fact.finding_id = $2 AND fact.finding_id <> ''", "AND FALSE",
		}, 1},
		"arm 4 (canonical key of the named fact) is FALSE": {[]string{
			"AND fact.canonical_key IN (SELECT identity_key.canonical_key FROM identity_keys AS identity_key)", "AND FALSE",
		}, 1},
		"identity_keys without its authority probe": {[]string{
			identityKeysHead + explainAuthorityLateral + "\n", identityKeysHead,
		}, 1},
	} {
		t.Run("seeded violation: "+name, func(t *testing.T) {
			changed := ExplainFindingIdentityFirstQuery
			for i := 0; i < len(violation.edits); i += 2 {
				old, replacement := violation.edits[i], violation.edits[i+1]
				count := strings.Count(changed, old)
				if count == 0 || (violation.want > 0 && count != violation.want) {
					t.Fatalf("the seeded violation found %d copies of %q, want %d", count, old, violation.want)
				}
				changed = strings.ReplaceAll(changed, old, replacement)
			}
			mismatches, _, _ := compare(changed)
			if len(mismatches) == 0 {
				t.Fatalf("the matrix did not catch the seeded violation %q: a regression here would ship", name)
			}
			t.Logf("%d of %d requests diverge from legacy", len(mismatches), len(requests))
		})
	}
}

// identityFirstPlanUsesIdentityIndexes reports whether every supports access
// in the identity-first plan goes through one of the identity probes (primary
// key, finding index, migration 370 canonical-key btree) and never through a
// sequential scan; it returns the reason when not.
func identityFirstPlanUsesIdentityIndexes(scans []string) (bool, string) {
	joined := strings.Join(scans, " | ")
	if len(scans) == 0 {
		return false, "the plan never scans the supports table"
	}
	if strings.Contains(joined, "Seq Scan") {
		return false, "sequential scan of the supports table"
	}
	for _, index := range []string{
		"supply_chain_impact_finding_supports_pkey",
		"supply_chain_impact_finding_supports_finding_idx",
		identityFirstCanonicalKeyIndex,
	} {
		if !strings.Contains(joined, index) {
			return false, "the plan never uses identity index " + index
		}
	}
	return true, ""
}

// identityFirstPlanText returns the text EXPLAIN of one statement under the
// given options (empty for a plain EXPLAIN), one plan line per row.
func identityFirstPlanText(t *testing.T, ctx context.Context, database *sql.DB, options, statement string, args []any) string {
	t.Helper()
	prefix := "EXPLAIN "
	if options != "" {
		prefix += "(" + options + ") "
	}
	rows, err := database.QueryContext(ctx, prefix+statement, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan: %v", err)
	}
	return plan.String()
}

var (
	identityFirstExecutionTime = regexp.MustCompile(`Execution Time: ([0-9.]+) ms`)
	identityFirstTempBlocks    = regexp.MustCompile(`temp (?:read=([0-9]+))?\s*(?:written=([0-9]+))?`)
)

// identityFirstAnalyze runs EXPLAIN (ANALYZE, BUFFERS) and returns the
// execution time in milliseconds and the temp blocks of the plan's top node
// (its Buffers line sums its children), so the proof records the time and the
// temp file use next to the shape it pins.
func identityFirstAnalyze(t *testing.T, ctx context.Context, database *sql.DB, statement string, args []any) (float64, int64) {
	t.Helper()
	plan := identityFirstPlanText(t, ctx, database, "ANALYZE, BUFFERS, TIMING OFF", statement, args)
	match := identityFirstExecutionTime.FindStringSubmatch(plan)
	if match == nil {
		t.Fatalf("no execution time in plan:\n%s", plan)
	}
	millis, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		t.Fatalf("parse execution time %q: %v", match[1], err)
	}
	var temp int64
	for _, line := range strings.Split(plan, "\n") {
		if !strings.Contains(line, "Buffers:") {
			continue
		}
		if m := identityFirstTempBlocks.FindStringSubmatch(line); m != nil {
			for _, field := range m[1:] {
				if n, err := strconv.ParseInt(field, 10, 64); err == nil {
					temp += n
				}
			}
		}
		break
	}
	return millis, temp
}

// TestIdentityFirstPlanDescendsThroughIdentityIndexesLive pins the #11370
// plan shape at the 144,000-support plan corpus: a finding id with a package
// and no CVE or advisory reaches the supports table through the fact, finding
// and canonical-key probes only, and every supports node carries the identity
// as its Index Cond (the section 7.2 rule planShapeViolations applies). The
// seeded RED half drops migration 370's index and requires both checkers to
// reject the plan; re-creating it must restore the descent. Bootstrap
// applying the shipped CONCURRENTLY file is the up proof of that file.
func TestIdentityFirstPlanDescendsThroughIdentityIndexesLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		10*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	seedSupportsPlanCorpus(t, ctx, database)
	var valid bool
	if err := database.QueryRowContext(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = $1::regclass`, identityFirstCanonicalKeyIndex).Scan(&valid); err != nil {
		t.Fatalf("migration 370 index state: %v", err)
	}
	if !valid {
		t.Fatalf("migration 370 index %s is not valid after bootstrap", identityFirstCanonicalKeyIndex)
	}
	const finding, pkg = "finding:plan:1:1", "pkg:npm/p1"
	var factID, canonicalKey string
	if err := database.QueryRowContext(ctx, `SELECT fact_id, canonical_key FROM supply_chain_impact_finding_supports WHERE finding_id = $1`, finding).Scan(&factID, &canonicalKey); err != nil {
		t.Fatalf("plan corpus row for %s: %v", finding, err)
	}
	shapes := map[string]packet.ExplanationFilter{
		"finding id hit":    {FindingID: finding, PackageID: pkg},
		"fact id hit":       {FindingID: factID, PackageID: pkg},
		"canonical key hit": {FindingID: canonicalKey, PackageID: pkg},
		"miss":              {FindingID: "finding:plan:no-such-identity", PackageID: pkg},
	}
	check := func(t *testing.T, filter packet.ExplanationFilter) (bool, string) {
		t.Helper()
		args := supplyChainImpactExplanationQueryArgs(ctx, filter, time.Now)
		scans, err := explainSupportsScans(ctx, database, ExplainFindingIdentityFirstQuery, args)
		if err != nil {
			t.Fatalf("explain identity-first: %v", err)
		}
		if ok, reason := identityFirstPlanUsesIdentityIndexes(scans); !ok {
			return false, fmt.Sprintf("%s (scans %v)", reason, scans)
		}
		plan := identityFirstPlanText(t, ctx, database, "", ExplainFindingIdentityFirstQuery, args)
		if violations := planShapeViolations(plan, identityFirstPlanColumns...); len(violations) != 0 {
			return false, fmt.Sprintf("plan-shape violations %v\n%s", violations, plan)
		}
		return true, ""
	}
	for name, filter := range shapes {
		if ok, reason := check(t, filter); !ok {
			t.Fatalf("%s: identity-first plan is not identity-driven: %s", name, reason)
		}
		args := supplyChainImpactExplanationQueryArgs(ctx, filter, time.Now)
		millis, temp := identityFirstAnalyze(t, ctx, database, ExplainFindingIdentityFirstQuery, args)
		// Reported, not gated: the 1,500 ms bar and the temp-block report
		// belong to the QA-replica run at the largest keys (#11370).
		t.Logf("%s: identity-first execution %.3f ms, temp blocks %d", name, millis, temp)
	}

	// Seeded RED: drop migration 370's index. The canonical-key arms lose
	// their descent and both checkers must reject the plan.
	if _, err := database.ExecContext(ctx, `DROP INDEX `+identityFirstCanonicalKeyIndex); err != nil {
		t.Fatalf("drop the canonical-key index: %v", err)
	}
	if ok, _ := check(t, shapes["canonical key hit"]); ok {
		t.Fatalf("the checkers accepted the identity-first plan without %s: they would not catch a missing index", identityFirstCanonicalKeyIndex)
	}
	// Up proof on scratch PG: re-create the same shape (the shipped file
	// builds it CONCURRENTLY, proven by the bootstrap above) and require the
	// descent back.
	if _, err := database.ExecContext(ctx, `CREATE INDEX `+identityFirstCanonicalKeyIndex+` ON supply_chain_impact_finding_supports (canonical_key)`); err != nil {
		t.Fatalf("re-create the canonical-key index: %v", err)
	}
	if ok, reason := check(t, shapes["canonical key hit"]); !ok {
		t.Fatalf("the re-created index did not restore the descent: %s", reason)
	}
}
