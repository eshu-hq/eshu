// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The supports table gains a nullable stable_fact_key (#10880 PR-C1 a): the key
// that links a finding across generations, copied from the fact so the stored
// read can leave fact_records. These tests pin that the upsert fills it and that
// it stays out of the write-on-change compare, so a replay writes no row version
// only to fill a key (arbiter-prc-design C1 a).

// upsertCompareTuples returns the two row tuples of the write-on-change guard:
// the stored columns and the incoming ones.
func upsertCompareTuples(t *testing.T) (existing, incoming string) {
	t.Helper()
	_, afterWhere, ok := strings.Cut(upsertSupplyChainImpactSupportsSQL, "WHERE (")
	if !ok {
		t.Fatal("the upsert has no write-on-change guard")
	}
	existing, rest, ok := strings.Cut(afterWhere, ")\n      IS DISTINCT FROM (")
	if !ok {
		t.Fatal("the guard has no IS DISTINCT FROM tuple")
	}
	incoming, _, ok = strings.Cut(rest, ")\nRETURNING")
	if !ok {
		t.Fatal("the guard's incoming tuple is not followed by RETURNING")
	}
	return existing, incoming
}

// TestSupportsUpsertFillsStableFactKeyOutsideTheCompare pins both halves of C1 a:
// the key is selected from the fact, inserted, and set on a row the upsert
// rewrites anyway, and it appears in neither side of the write-on-change guard.
func TestSupportsUpsertFillsStableFactKeyOutsideTheCompare(t *testing.T) {
	t.Parallel()

	sql := upsertSupplyChainImpactSupportsSQL
	for name, want := range map[string]string{
		"selected from the fact": "fact.stable_fact_key AS stable_fact_key",
		"set on a rewritten row": "stable_fact_key = EXCLUDED.stable_fact_key",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("the supports upsert is not %s: missing %q", name, want)
		}
	}
	insertColumns, _, _ := strings.Cut(sql, ")\n")
	if !strings.Contains(insertColumns, "stable_fact_key") {
		t.Errorf("the supports upsert does not insert stable_fact_key: column list %q", insertColumns)
	}
	existing, incoming := upsertCompareTuples(t)
	if strings.Contains(existing, "stable_fact_key") || strings.Contains(incoming, "stable_fact_key") {
		t.Fatalf("stable_fact_key is inside the write-on-change guard (existing %q, incoming %q): a replay would rewrite every row only to fill the key", existing, incoming)
	}
	// Non-vacuity: the guard still compares every derived column.
	for _, column := range supplyChainImpactSupportColumns {
		if !strings.Contains(existing, "supports."+column.name) || !strings.Contains(incoming, "EXCLUDED."+column.name) {
			t.Errorf("the guard no longer compares %s", column.name)
		}
	}
}

// TestSupportsProofSyncWritesThroughTheKeyFillingUpsert proves the proof sync
// (the test-only successor of the retired backfill's write path) lists fact
// ids and then writes through the maintainer's upsert, so it fills the key
// for the rows it writes: upsertSupports calls UpsertImpactSupports, the
// method that runs the statement pinned above, and no statement of its own
// writes supports.
func TestSupportsProofSyncWritesThroughTheKeyFillingUpsert(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("supply_chain_impact_supports_proof_export_test.go")
	if err != nil {
		t.Fatalf("read the proof sync source: %v", err)
	}
	source := string(raw)
	if !strings.Contains(source, "UpsertImpactSupports(") {
		t.Fatal("the proof sync no longer writes through UpsertImpactSupports: synced supports would not carry the key")
	}
	if regexp.MustCompile(`INSERT INTO supply_chain_impact_finding_supports(\s|\()`).MatchString(source) {
		t.Fatal("the proof sync carries its own supports INSERT: it would bypass the key-filling upsert")
	}
}

// TestSupportsStableFactKeyMigrationIsAdditiveAndNullable pins the migration
// shape: one nullable column, no default, added idempotently, so a binary of the
// previous release that names its columns reads and writes the table unchanged.
func TestSupportsStableFactKeyMigrationIsAdditiveAndNullable(t *testing.T) {
	t.Parallel()

	matches, err := filepath.Glob(filepath.Join("migrations", "*_supply_chain_impact_finding_supports_stable_fact_key.sql"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("stable_fact_key migration files = %v (err %v), want exactly one", matches, err)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatalf("read %s: %v", matches[0], err)
	}
	var statements []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			statements = append(statements, line)
		}
	}
	body := strings.Join(statements, "\n")
	add := regexp.MustCompile(`(?is)ALTER\s+TABLE\s+supply_chain_impact_finding_supports\s+ADD\s+COLUMN\s+IF\s+NOT\s+EXISTS\s+stable_fact_key\s+TEXT\s*;`)
	if !add.MatchString(body) {
		t.Fatalf("migration body is not one idempotent nullable ADD COLUMN stable_fact_key TEXT:\n%s", body)
	}
	for _, forbidden := range []string{"NOT NULL", "DEFAULT", "UPDATE", "INDEX"} {
		if strings.Contains(strings.ToUpper(body), forbidden) {
			t.Errorf("migration body contains %q: the column must be nullable, unfilled and unindexed here", forbidden)
		}
	}
}

// supportsContractBaseStatementCount is how many statements the version-1
// contract covered before #10880 PR-C2 h appended the writer's in-memory
// upsert, under the list as it stands after #12921 dropped the same three
// retired backfill/fence statements (chunk, completion, readiness) from
// every era's list: the fact upsert, the retraction delete and the writer
// setting remain.
const supportsContractBaseStatementCount = 3

// supportsContractVersion1BasePin is the version-1 contract hash before C1 a
// added the fill-only column, over the base-era statements as they stand
// after #12921 dropped the same three retired statements from every era.
const supportsContractVersion1BasePin = "06aefe7e4b35e90419b55ff9e0aef741f850d9783b8200d1f3330104b1e2fe1a"

// TestStableFactKeyDoesNotChangeTheVersion1Statements is the differential that
// lets the version-1 pin be re-pinned instead of bumped. A bump re-runs the
// supports backfill from the start on every install and answers 503 on every
// supports read until it finishes; the column added here changes no existing
// support row, so the pin moves only if the statements differ from the base ones
// by the fill-only column alone. Rendering the shipped statements with no
// fill-only column must hash to the base pin; the shipped statements must not.
func TestStableFactKeyDoesNotChangeTheVersion1Statements(t *testing.T) {
	t.Parallel()

	statements := supplyChainImpactSupportsContractStatements()
	baseUpsert := supplyChainImpactUpsertSupportsStatementGuarded(
		supplyChainImpactSupportsSelectSQLWith("fact.fact_id = ANY($1::text[])", nil), nil, nil)
	if statements[0] == baseUpsert {
		t.Fatal("the shipped upsert equals the no-fill render: the fill-only column is not in it")
	}
	// The statements the version-1 pin covered before PR-C2 h appended the in-memory upsert.
	base := stripCanonicalKeyHostDiscriminator(append([]string{baseUpsert}, statements[1:supportsContractBaseStatementCount]...))
	if got := supplyChainImpactSupportsContractHashOf(base); got != supportsContractVersion1BasePin {
		t.Fatalf("the no-fill render hashes to %s, want the base version-1 pin %s: the statements differ from the base by more than the fill-only column", got, supportsContractVersion1BasePin)
	}
	if got := supplyChainImpactSupportsContractHashOf(statements); got == supportsContractVersion1BasePin {
		t.Fatal("the shipped statements still hash to the base pin: the pin was not re-derived")
	}
	if len(statements) <= supportsContractBaseStatementCount {
		t.Fatalf("the contract covers %d statements, want more than the %d the base pin hashed", len(statements), supportsContractBaseStatementCount)
	}
}

// supportsContractBeforeKeyPresencePin is the version-1 first-3 pin after
// PR-C1 a and PR-C2 h and before #9975 round 6 added the key_presence
// fill-only column, kept so the differential below proves the re-pin changes
// nothing else.
const supportsContractBeforeKeyPresencePin = "5e1953da11bf2a7b454181cf06ef15ff8882b224f54d7884b137ff5ec6b66724"

// supportsContractFullBeforeKeyPresencePin is the version-1 full-list pin
// before #9975 round 6: the previous pins[1] value, kept for the full-list
// differential in the contract test.
const supportsContractFullBeforeKeyPresencePin = "602ad001b9ce9d8ac59bf8920fc629f764286852e5b9a13bfd6f7781f7661559"

// supportsContractWithKeyPresencePin is the version-1 pin after the
// key_presence fill-only column: same statements, both upserts additionally
// filling key_presence from the payload-derived bitmask.
const supportsContractWithKeyPresencePin = "b0fc958d06ac57add57119297b7310839344fa7e4e531a5c53206c75cb9ef871"

// supportsContractBeforeOwnerScopePin is the version-1 full-list pin after
// #11780 and before #11943 Stage 1 added the owner_scope_id fill-only column.
const supportsContractBeforeOwnerScopePin = "12a152d6669c5304c430e12a608d4f535e24a259ea28586f5d976704b32e57bc"

// stableKeyOnlyFillColumns is the fill-only list before #9975 round 6: the
// differential renders the covered upserts over it so the re-pin proves the
// only change is the key_presence column.
func stableKeyOnlyFillColumns() []supplyChainImpactSupportColumn {
	var out []supplyChainImpactSupportColumn
	for _, column := range supplyChainImpactSupportFillOnlyColumns {
		if column.name == "stable_fact_key" {
			out = append(out, column)
		}
	}
	return out
}

// preOwnerScopeFillColumns is the fill-only list before #11943 Stage 1 added
// owner_scope_id and #12366 added known_exploited (stable_fact_key +
// key_presence).
func preOwnerScopeFillColumns() []supplyChainImpactSupportColumn {
	var out []supplyChainImpactSupportColumn
	for _, column := range supplyChainImpactSupportFillOnlyColumns {
		if column.name != "owner_scope_id" && column.name != "known_exploited" {
			out = append(out, column)
		}
	}
	return out
}

var canonicalKeyHostDiscriminatorPattern = regexp.MustCompile(`,\n\s*` + regexp.QuoteMeta(supplyChainImpactCanonicalKeyHostExpr("fact.payload")))

// stripCanonicalKeyHostDiscriminator removes the additive #12310 non-digest
// host/subject discriminator from canonical_key expressions so historical
// version-1 base-pin differentials verify that nothing else changed.
func stripCanonicalKeyHostDiscriminator(statements []string) []string {
	out := make([]string, len(statements))
	for i, s := range statements {
		out[i] = canonicalKeyHostDiscriminatorPattern.ReplaceAllString(s, "")
	}
	return out
}

// strippedOfOwnerScope renders the shipped contract statements with the
// pre-#11943 fill-only list (without owner_scope_id).
func strippedOfOwnerScope() []string {
	pre := preOwnerScopeFillColumns()
	factUpsert := supplyChainImpactUpsertSupportsStatementWith(
		supplyChainImpactSupportsSelectSQLWith("fact.fact_id = ANY($1::text[])", pre), pre)
	rowsUpsert := supplyChainImpactUpsertSupportsStatementWith(
		supplyChainImpactSupportRowsSelectSQLWith(pre), pre)
	statements := supplyChainImpactSupportsContractStatements()
	statements[0] = factUpsert
	statements[len(statements)-1] = rowsUpsert
	return stripCanonicalKeyHostDiscriminator(statements)
}

// strippedOfKeyPresence renders the shipped contract statements with the
// pre-key-presence fill-only list: the differential input for both re-pins.
// The in-memory upsert keeps the row source it had when those pins were taken
// (the per-reference payload cast #11780 replaced), so the pins stay comparable.
func strippedOfKeyPresence() []string {
	stableOnly := stableKeyOnlyFillColumns()
	factUpsert := supplyChainImpactUpsertSupportsStatementGuarded(
		supplyChainImpactSupportsSelectSQLWith("fact.fact_id = ANY($1::text[])", stableOnly),
		stableOnly, supplyChainImpactSupportsGuardIgnoredPayloadKeys)
	rowsUpsert := supplyChainImpactUpsertSupportsStatementWith(
		supportRowsSelectSQLCastPerReference(stableOnly), stableOnly)
	statements := supplyChainImpactSupportsContractStatements()
	statements[0] = factUpsert
	statements[len(statements)-1] = rowsUpsert
	return stripCanonicalKeyHostDiscriminator(statements)
}

// TestRowsUpsertOnlyAppendsToTheVersion1Contract proves the PR-C2 h re-pin is an
// append, extended by the #9975 round-6 key_presence and #11943 Stage 1
// owner_scope_id fill-only columns: stripping owner_scope_id hashes to the
// pre-#11943 full pin, and stripping key_presence hashes to the pre-key-presence
// pin, so the version stays 1 with zero 503 outage.
func TestRowsUpsertOnlyAppendsToTheVersion1Contract(t *testing.T) {
	t.Parallel()

	statements := supplyChainImpactSupportsContractStatements()
	if statements[len(statements)-1] != upsertSupplyChainImpactSupportRowsSQL {
		t.Fatal("the appended statement is not the writer's in-memory upsert")
	}
	// Differential (#11943 Stage 1): stripping owner_scope_id hashes to the
	// previous version-1 full pin and its first-6 key-presence pin.
	withoutOwner := strippedOfOwnerScope()
	if got := supplyChainImpactSupportsContractHashOf(withoutOwner); got != supportsContractBeforeOwnerScopePin {
		t.Fatalf("statements stripped of owner_scope_id hash to %s, want pre-#11943 pin %s", got, supportsContractBeforeOwnerScopePin)
	}
	if got := supplyChainImpactSupportsContractHashOf(withoutOwner[:supportsContractBaseStatementCount]); got != supportsContractWithKeyPresencePin {
		t.Fatalf("the pre-#11943 first %d statements hash to %s, want the key-presence pin %s", supportsContractBaseStatementCount, got, supportsContractWithKeyPresencePin)
	}
	// Differential: without key_presence the same statements hash to the
	// pre-key-presence pin, so the re-pin adds only that column.
	stripped := strippedOfKeyPresence()
	if got := supplyChainImpactSupportsContractHashOf(stripped[:supportsContractBaseStatementCount]); got != supportsContractBeforeKeyPresencePin {
		t.Fatalf("the stripped first %d statements hash to %s, want the pre-key-presence pin %s", supportsContractBaseStatementCount, got, supportsContractBeforeKeyPresencePin)
	}
}
