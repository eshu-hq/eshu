// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"crypto/sha256"
	"database/sql"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// collectorInstanceProjectionGoldenRow is one pinned version-1 derivation: the
// canonical configuration text and the (configuration->'scan_interval')::text
// value in, the stored extension_hosted and scan_interval_ns out.
type collectorInstanceProjectionGoldenRow struct {
	name           string
	configuration  string
	scanInterval   sql.NullString
	wantHosted     bool
	wantIntervalNS sql.NullInt64
	wantMalformed  bool
}

func nullText(value string) sql.NullString { return sql.NullString{String: value, Valid: true} }

func nanos(d time.Duration) sql.NullInt64 { return sql.NullInt64{Int64: int64(d), Valid: true} }

// collectorInstanceProjectionGolden pins derivation version 1. A change to
// activation.IsConfiguration or schedule.ParseScanIntervalValue that moves any
// row here must bump CollectorInstanceProjectionVersion and ship the
// drop-and-re-add migration for projection_current (#11715); otherwise rows
// derived by the old rule stay marked current.
var collectorInstanceProjectionGolden = []collectorInstanceProjectionGoldenRow{
	// extension_hosted: a document that fails to decode as an activation
	// config counts as hosted, because the generic planner owns its error.
	{name: "host string", configuration: `{"host": "https://x"}`, wantHosted: true},
	{name: "runtime string", configuration: `{"runtime": "x"}`, wantHosted: true},
	{name: "publisher number", configuration: `{"publisher": 7}`, wantHosted: true},
	{name: "schema_version number", configuration: `{"schema_version": 7}`, wantHosted: true},
	{
		name:          "full activation document",
		configuration: `{"runtime": {"adapter": "process", "sdk_protocol": "collector-sdk/v1alpha1"}, "publisher": "eshu", "component_id": "dev.eshu.example", "config_handle": "example", "schema_version": "eshu.component.instance.v1", "manifest_digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000", "component_version": "1.0.0"}`,
		wantHosted:    true,
	},
	{name: "blank", configuration: ``, wantHosted: false},
	{name: "empty object", configuration: `{}`, wantHosted: false},
	{name: "array", configuration: `[]`, wantHosted: true},
	{name: "string", configuration: `"x"`, wantHosted: true},
	{name: "null", configuration: `null`, wantHosted: false},
	{name: "number", configuration: `7`, wantHosted: true},
	{name: "in-tree target", configuration: `{"targets": [{"org": "eshu-hq"}]}`, wantHosted: false},
	// scan_interval: NULL unless set and readable; a set value keeps its sign.
	{name: "interval 15m", configuration: `{"scan_interval": "15m"}`, scanInterval: nullText(`"15m"`), wantIntervalNS: nanos(15 * time.Minute)},
	{name: "interval 0s", configuration: `{"scan_interval": "0s"}`, scanInterval: nullText(`"0s"`), wantIntervalNS: nanos(0)},
	{name: "interval -5m", configuration: `{"scan_interval": "-5m"}`, scanInterval: nullText(`"-5m"`), wantIntervalNS: nanos(-5 * time.Minute)},
	{name: "interval number", configuration: `{"scan_interval": 12}`, scanInterval: nullText(`12`), wantMalformed: true},
	{name: "interval null", configuration: `{"scan_interval": null}`, scanInterval: nullText(`null`), wantMalformed: true},
	{name: "interval empty string", configuration: `{"scan_interval": ""}`, scanInterval: nullText(`""`)},
	{name: "interval bogus", configuration: `{"scan_interval": "bogus"}`, scanInterval: nullText(`"bogus"`), wantMalformed: true},
	{name: "interval max hours", configuration: `{"scan_interval": "2562047h"}`, scanInterval: nullText(`"2562047h"`), wantIntervalNS: nanos(2562047 * time.Hour)},
	{name: "interval overflow", configuration: `{"scan_interval": "2562048h"}`, scanInterval: nullText(`"2562048h"`), wantMalformed: true},
	{name: "interval absent", configuration: `{"provider": "github"}`},
	// #12470: a component activation's top-level scan_interval sizes the
	// status window like any other instance's.
	{
		name:           "activation with scan_interval",
		configuration:  `{"host": {"scope": {"id": "aws:123456789012:us-east-1:core", "kind": "aws"}, "source_system": "aws"}, "runtime": {"adapter": "process", "sdk_protocol": "collector-sdk/v1alpha1"}, "publisher": "eshu", "component_id": "dev.eshu.collector.aws", "config_handle": "aws-core", "scan_interval": "24h", "schema_version": "eshu.component.instance.v1", "manifest_digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000", "component_version": "1.0.0"}`,
		scanInterval:   nullText(`"24h"`),
		wantHosted:     true,
		wantIntervalNS: nanos(24 * time.Hour),
	},
}

func TestCollectorInstanceProjectionGoldenCorpusVersion1(t *testing.T) {
	t.Parallel()

	if CollectorInstanceProjectionVersion != 1 {
		t.Fatalf("CollectorInstanceProjectionVersion = %d; re-pin this corpus for the new derivation", CollectorInstanceProjectionVersion)
	}
	for _, row := range collectorInstanceProjectionGolden {
		got := deriveCollectorInstanceProjection(row.configuration, row.scanInterval)
		if got.extensionHosted != row.wantHosted {
			t.Errorf("%s: extension_hosted = %t, want %t", row.name, got.extensionHosted, row.wantHosted)
		}
		if ns := got.scanIntervalNanoseconds(); ns != row.wantIntervalNS {
			t.Errorf("%s: scan_interval_ns = %+v, want %+v", row.name, ns, row.wantIntervalNS)
		}
		if got.scanIntervalMalformed != row.wantMalformed {
			t.Errorf("%s: malformed = %t, want %t", row.name, got.scanIntervalMalformed, row.wantMalformed)
		}
		// The status layer's interval is zero whenever the stored column is NULL.
		if want := time.Duration(row.wantIntervalNS.Int64); got.scanInterval != want {
			t.Errorf("%s: scan interval = %s, want %s", row.name, got.scanInterval, want)
		}
	}
}

func TestCollectorInstanceConfigurationSHA256HashesTheExactText(t *testing.T) {
	t.Parallel()

	text := `{"scan_interval": "15m"}`
	want := sha256.Sum256([]byte(text))
	if got := collectorInstanceConfigurationSHA256(text); string(got) != string(want[:]) {
		t.Fatalf("digest = %x, want %x", got, want)
	}
	if got := collectorInstanceConfigurationSHA256(`{"scan_interval":"15m"}`); string(got) == string(want[:]) {
		t.Fatal("digest ignored a byte difference; it must hash the exact canonical text")
	}
}

func collectorInstanceProjectionMigration(t *testing.T) Definition {
	t.Helper()
	for _, definition := range BootstrapDefinitions() {
		if definition.Name == "collector_instances_projection" {
			return definition
		}
	}
	t.Fatal("collector_instances_projection migration is not registered")
	return Definition{}
}

// stripLeadingSQLComments drops the header comment block of a migration file.
func stripLeadingSQLComments(sqlText string) string {
	lines := strings.Split(sqlText, "\n")
	for len(lines) > 0 {
		trimmed := strings.TrimSpace(lines[0])
		if trimmed != "" && !strings.HasPrefix(trimmed, "--") {
			break
		}
		lines = lines[1:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func TestCollectorInstanceProjectionMigrationMatchesSchemaMirror(t *testing.T) {
	t.Parallel()

	migration := collectorInstanceProjectionMigration(t)
	if got, want := stripLeadingSQLComments(migration.SQL), strings.TrimSpace(collectorInstanceProjectionSchemaSQL); got != want {
		t.Fatalf("migration 367 body and collectorInstanceProjectionSchemaSQL differ:\nmigration:\n%s\nconstant:\n%s", got, want)
	}
	if !strings.Contains(workflowCoordinatorStateSchemaSQL, strings.TrimSpace(collectorInstanceProjectionSchemaSQL)) {
		t.Fatal("workflowCoordinatorStateSchemaSQL does not carry the projection DDL, so EnsureSchema tables would miss the columns")
	}
}

func TestCollectorInstanceProjectionVersionMatchesMigrationLiteral(t *testing.T) {
	t.Parallel()

	match := regexp.MustCompile(`projection_version IS NOT DISTINCT FROM (\d+)`).FindStringSubmatch(collectorInstanceProjectionMigration(t).SQL)
	if match == nil {
		t.Fatal("migration 367 does not pin a projection_version literal in projection_current")
	}
	literal, err := strconv.Atoi(match[1])
	if err != nil {
		t.Fatalf("parse version literal %q: %v", match[1], err)
	}
	if literal != CollectorInstanceProjectionVersion {
		t.Fatalf("migration projection_version literal = %d, CollectorInstanceProjectionVersion = %d; bump both together", literal, CollectorInstanceProjectionVersion)
	}
}

func TestUpsertCollectorInstanceQueryWritesProjectionInBothLists(t *testing.T) {
	t.Parallel()

	insertList, conflictSet, ok := strings.Cut(upsertCollectorInstanceQuery, "ON CONFLICT (instance_id) DO UPDATE")
	if !ok {
		t.Fatal("upsertCollectorInstanceQuery has no ON CONFLICT branch")
	}
	for _, column := range []string{"extension_hosted", "scan_interval_ns", "projection_version", "projection_source_sha256"} {
		if !strings.Contains(insertList, "    "+column+",") && !strings.Contains(insertList, "    "+column+"\n") {
			t.Errorf("INSERT column list does not name %s", column)
		}
		if !strings.Contains(conflictSet, column+" = EXCLUDED."+column) {
			t.Errorf("ON CONFLICT SET list does not set %s from EXCLUDED", column)
		}
	}
	if strings.Contains(upsertCollectorInstanceQuery, "projection_current") {
		t.Error("the upsert writes projection_current; it is generated and must never be written")
	}
}
