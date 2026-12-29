// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// scannerAdmissionAuthorityFunction names the admission proof function whose
// denial classes this guard pins (#9299 P2-3).
const scannerAdmissionAuthorityFunction = "eshu_security.validate_scanner_source_admission_v1"

// scannerAdmissionFatalRaises is the exact allowlist of RAISE messages the
// effective admission authority definition may contain. Every other denial
// inside that definition must be a no-row RETURN (a counted per-binding
// skip), never an exception: inside the single admission transaction an
// exception aborts the whole page including healthy siblings. A new RAISE
// fails this guard until it is classified here.
var scannerAdmissionFatalRaises = []string{
	"scanner canonical admission input invalid",
	"scanner local boundary invalid",
	"scanner hosted boundary invalid",
	"scanner and source instances cannot coincide",
}

// scannerAdmissionDefiningMigrations is the exact set of migration files
// allowed to (re)define the admission authority function. A future
// redefinition outside this set bypasses the raise allowlist below.
var scannerAdmissionDefiningMigrations = []string{
	"002_baseline_public_only.sql",
}

var scannerAdmissionRaisePattern = regexp.MustCompile(`RAISE\s+EXCEPTION\s+'([^']+)'`)

// admissionAuthorityRaiseMessages extracts every RAISE EXCEPTION message
// from one function definition body, in source order.
func admissionAuthorityRaiseMessages(definitionSQL string) []string {
	var messages []string
	for _, match := range scannerAdmissionRaisePattern.FindAllStringSubmatch(definitionSQL, -1) {
		messages = append(messages, match[1])
	}
	return messages
}

// admissionAuthorityDefinitions returns the embedded definitions that
// (re)define the admission authority function, ordered by migration
// sequence with the effective (highest-numbered) definition last.
func admissionAuthorityDefinitions(defs []Definition) []Definition {
	var out []Definition
	for _, def := range defs {
		if containsSQLForTest(def.SQL, "FUNCTION "+scannerAdmissionAuthorityFunction+"(") {
			out = append(out, def)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return migrationSequenceNumber(out[i].Path) < migrationSequenceNumber(out[j].Path)
	})
	return out
}

func migrationSequenceNumber(defPath string) int {
	base := defPath
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	digits := base
	if i := strings.Index(digits, "_"); i >= 0 {
		digits = digits[:i]
	}
	sequence, err := strconv.Atoi(digits)
	if err != nil {
		return -1
	}
	return sequence
}

func baseNames(defs []Definition) []string {
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		name := def.Path
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, value := range a {
		counts[value]++
	}
	for _, value := range b {
		counts[value]--
		if counts[value] < 0 {
			return false
		}
	}
	return true
}

// TestScannerAdmissionAuthorityRaiseAllowlist pins the denial classes of the
// effective admission authority definition: exactly the fatal allowlist may
// raise, and exactly the known migrations may define the function.
func TestScannerAdmissionAuthorityRaiseAllowlist(t *testing.T) {
	defining := admissionAuthorityDefinitions(BootstrapDefinitions())
	if got, want := baseNames(defining), scannerAdmissionDefiningMigrations; !equalStringSets(got, want) {
		t.Fatalf("admission authority defining migrations = %v, want %v", got, want)
	}
	effective := defining[len(defining)-1]
	// Wave 2A: the effective definition is the whole 002 baseline, so the
	// allowlist applies to the admission authority function body only.
	start := strings.LastIndex(effective.SQL, "CREATE OR REPLACE FUNCTION "+scannerAdmissionAuthorityFunction+"(")
	if start < 0 {
		t.Fatalf("effective %s does not define %s", effective.Path, scannerAdmissionAuthorityFunction)
	}
	body := effective.SQL[start:]
	if end := strings.Index(body, "REVOKE ALL ON FUNCTION "+scannerAdmissionAuthorityFunction+"("); end >= 0 {
		body = body[:end]
	}
	if got, want := admissionAuthorityRaiseMessages(body), scannerAdmissionFatalRaises; !equalStringSets(got, want) {
		t.Fatalf("effective %s raises = %v, want exactly %v", effective.Path, got, want)
	}
}

// TestScannerAdmissionAuthorityV2RaiseAllowlist pins the exact fatal raise
// allowlists and zero collector_instances / workflow_* coupling for every
// split claim-plane entrypoint in migration 554 (#13294).
func TestScannerAdmissionAuthorityV2RaiseAllowlist(t *testing.T) {
	var v2Defs []Definition
	for _, def := range BootstrapDefinitions() {
		if containsSQLForTest(def.SQL, "FUNCTION eshu_security.validate_scanner_source_admission_v2(") {
			v2Defs = append(v2Defs, def)
		}
	}
	if got, want := baseNames(v2Defs), []string{"002_baseline_public_only.sql"}; !equalStringSets(got, want) {
		t.Fatalf("v2 admission authority defining migrations = %v, want %v", got, want)
	}
	for _, pubPath := range []string{
		"go/internal/storage/postgres/migrations/002_baseline_public_only.sql",
	} {
		if !publicOnlyMigrationPaths[pubPath] {
			t.Fatalf("%s must be marked true in publicOnlyMigrationPaths", pubPath)
		}
	}
	sqlText := v2Defs[0].SQL
	for _, tc := range []struct {
		fn   string
		want []string
	}{
		{
			fn:   "eshu_security.validate_scanner_source_admission_v2(",
			want: scannerAdmissionFatalRaises,
		},
		{
			fn:   "eshu_security.sync_scanner_instance_authority_epoch_v1(",
			want: []string{"scanner instance authority epoch input invalid"},
		},
		{
			fn:   "eshu_security.record_scanner_attempt_status_v1(",
			want: []string{"scanner attempt status input invalid"},
		},
	} {
		start := strings.Index(sqlText, "CREATE OR REPLACE FUNCTION "+tc.fn)
		if start < 0 {
			t.Fatalf("missing function %s in %s", tc.fn, v2Defs[0].Path)
		}
		end := strings.Index(sqlText[start:], "REVOKE ALL ON FUNCTION "+tc.fn)
		if end < 0 {
			t.Fatalf("missing REVOKE boundary for %s in %s", tc.fn, v2Defs[0].Path)
		}
		body := sqlText[start : start+end]
		if got := admissionAuthorityRaiseMessages(body); !equalStringSets(got, tc.want) {
			t.Fatalf("%s raises = %v, want exactly %v", tc.fn, got, tc.want)
		}
		for _, forbidden := range []string{"public.collector_instances", "public.workflow_runs", "public.workflow_work_items", "public.workflow_claims"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("%s must not reference %s", tc.fn, forbidden)
			}
		}
	}

	var v2WorkerDefs []Definition
	for _, def := range BootstrapDefinitions() {
		if containsSQLForTest(def.SQL, "FUNCTION eshu_security.authorize_scanner_attempt_v2(") {
			v2WorkerDefs = append(v2WorkerDefs, def)
		}
	}
	if got, want := baseNames(v2WorkerDefs), []string{"002_baseline_public_only.sql"}; !equalStringSets(got, want) {
		t.Fatalf("555b defining migrations = %v, want %v", got, want)
	}
	sql555 := v2WorkerDefs[0].SQL
	for _, fn := range []string{
		"eshu_security.start_running_image_collection_v2(",
		"eshu_security.publish_running_image_generation_v2(",
		"eshu_security.authorize_scanner_attempt_v2(",
		"eshu_security.record_scanner_scan_result_v1(",
	} {
		start := strings.Index(sql555, "CREATE OR REPLACE FUNCTION "+fn)
		if start < 0 {
			t.Fatalf("missing function %s in 555", fn)
		}
		end := strings.Index(sql555[start:], "REVOKE ALL ON FUNCTION "+fn)
		if end < 0 {
			t.Fatalf("missing REVOKE boundary for %s in 555", fn)
		}
		body := sql555[start : start+end]
		for _, forbidden := range []string{"public.collector_instances", "public.workflow_runs", "public.workflow_work_items", "public.workflow_claims"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("%s must not reference %s", fn, forbidden)
			}
		}
	}
}

// TestScannerAdmissionAuthorityRaiseAllowlistDetectsViolation is the
// seeded-violation RED half of the guard: a planted extra RAISE and a
// converted fatal must both break the allowlist comparison the real guard
// relies on.
func TestScannerAdmissionAuthorityRaiseAllowlistDetectsViolation(t *testing.T) {
	extraRaise := `CREATE OR REPLACE FUNCTION eshu_security.validate_scanner_source_admission_v1() RETURNS void AS $$
BEGIN
    RAISE EXCEPTION 'scanner canonical admission input invalid';
    RAISE EXCEPTION 'scanner brand new authority outage';
END; $$;`
	if got := admissionAuthorityRaiseMessages(extraRaise); equalStringSets(got, scannerAdmissionFatalRaises) {
		t.Fatalf("planted extra RAISE passed the allowlist: %v", got)
	}
	convertedFatal := `CREATE OR REPLACE FUNCTION eshu_security.validate_scanner_source_admission_v1() RETURNS void AS $$
BEGIN
    IF NOT FOUND THEN RETURN; END IF;
    RAISE EXCEPTION 'scanner hosted boundary invalid';
END; $$;`
	if got := admissionAuthorityRaiseMessages(convertedFatal); equalStringSets(got, scannerAdmissionFatalRaises) {
		t.Fatalf("converted fatal passed the allowlist: %v", got)
	}
	unknownRedefinition := []Definition{
		{Name: "x", Path: "go/internal/storage/postgres/migrations/999_sneaky.sql", SQL: extraRaise},
	}
	if got := baseNames(admissionAuthorityDefinitions(unknownRedefinition)); equalStringSets(got, scannerAdmissionDefiningMigrations) {
		t.Fatalf("unknown redefinition passed the defining set: %v", got)
	}
}
