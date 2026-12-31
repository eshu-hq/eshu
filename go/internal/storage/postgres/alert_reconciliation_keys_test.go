// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestSecurityAlertReconciliationKeyRowsMapsAllSixArms proves every legacy
// six-arm predicate value lands in the sidecar verbatim: repository_id,
// package_id, each cve_ids element plus the scalar cve_id in one 'cve'
// space, each ghsa_ids element plus the scalar advisory_id in one
// 'advisory' space (#10875).
func TestSecurityAlertReconciliationKeyRowsMapsAllSixArms(t *testing.T) {
	t.Parallel()

	rows := securityAlertReconciliationKeyRows([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload: map[string]any{
			"repository_id": "  acme/app  ",
			"package_id":    "pkg:npm/left-pad",
			"cve_ids":       []any{"CVE-2024-0001", "CVE-2024-0002"},
			"cve_id":        "CVE-2024-0003",
			"ghsa_ids":      []any{"GHSA-aaaa-bbbb-cccc"},
			"advisory_id":   "GHSA-dddd-eeee-ffff",
		},
	}})
	got := make(map[string]map[string]bool)
	for _, row := range rows {
		if got[row.KeyKind] == nil {
			got[row.KeyKind] = make(map[string]bool)
		}
		got[row.KeyKind][row.KeyValue] = true
	}
	for kind, want := range map[string][]string{
		"repository": {"  acme/app  "},
		"package":    {"pkg:npm/left-pad"},
		"cve":        {"CVE-2024-0001", "CVE-2024-0002", "CVE-2024-0003"},
		"advisory":   {"GHSA-aaaa-bbbb-cccc", "GHSA-dddd-eeee-ffff"},
	} {
		for _, value := range want {
			if !got[kind][value] {
				t.Errorf("missing (%s, %q) in %v", kind, value, rows)
			}
		}
	}
	if len(rows) != 7 {
		t.Fatalf("len(rows) = %d, want 7", len(rows))
	}
}

// TestSecurityAlertReconciliationKeyRowsMirrorExistsSemantics proves the
// extraction mirrors ?| exactly: array string elements become values,
// object keys become values, and any other array/object shape yields nothing
// (#10875). Scalar arms instead coerce numbers and bools the way ->>
// renders them, so the numeric cve_id below lands as its text form.
func TestSecurityAlertReconciliationKeyRowsMirrorExistsSemantics(t *testing.T) {
	t.Parallel()

	rows := securityAlertReconciliationKeyRows([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "reducer_package_consumption_correlation",
		Payload: map[string]any{
			"cve_ids":    map[string]any{"CVE-2024-0001": map[string]any{}, "other": 1},
			"ghsa_ids":   []any{"GHSA-1", 42, nil, map[string]any{}},
			"cve_id":     42,
			"package_id": []any{"not-a-string"},
		},
	}})
	got := make(map[string]bool)
	for _, row := range rows {
		got[row.KeyKind+"\x00"+row.KeyValue] = true
	}
	for _, want := range []string{"cve\x00CVE-2024-0001", "cve\x00other", "cve\x0042", "advisory\x00GHSA-1"} {
		if !got[want] {
			t.Errorf("missing %q in %v", want, rows)
		}
	}
	if len(rows) != 4 {
		t.Fatalf("len(rows) = %d, want 4 (only array/object shapes yield nothing)", len(rows))
	}
}

// TestSecurityAlertReconciliationKeyRowsCoerceScalarIDsLikeArrowArrow proves
// the scalar arms coerce JSON scalars the way the legacy query's payload->>
// renders them: numbers and bools become their text form instead of
// vanishing, while null, missing, and compound values still yield nothing
// (issue #10875). The sibling relationshipReferencePayloadText sets the
// contract (fmt.Sprint); this writer matches it.
//
// Boundary pinned here, not hidden: float64 cannot preserve a scaled lexeme
// (12345.0 decodes to 12345 and renders "12345" while ->> renders
// "12345.0") nor >2^53 precision (9007199254740993 rounds before either
// side renders). A corpus census over the QA environment (88M facts, every
// id field of all 7.7M security-kind facts 100% strings) shows these shapes
// do not occur in practice, so keyed/legacy exactness holds on real data;
// the coercion below is defense-in-depth for off-path payloads.
func TestSecurityAlertReconciliationKeyRowsCoerceScalarIDsLikeArrowArrow(t *testing.T) {
	t.Parallel()

	rows := securityAlertReconciliationKeyRows([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload: map[string]any{
			"repository_id": float64(12345),
			"package_id":    true,
			"cve_id":        "CVE-2024-0001",
			"advisory_id":   nil,
		},
	}, {
		FactID:       "fact-2",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload: map[string]any{
			"repository_id": map[string]any{"nested": "object"},
			"package_id":    []any{"array"},
		},
	}, {
		FactID:       "fact-3",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload: map[string]any{
			"repository_id": float64(12345),
			"package_id":    1e21,
			"cve_id":        float64(9007199254740993),
		},
	}})
	got := make(map[string]map[string]bool)
	for _, row := range rows {
		if got[row.FactID] == nil {
			got[row.FactID] = make(map[string]bool)
		}
		got[row.FactID][row.KeyKind+"\x00"+row.KeyValue] = true
	}
	for _, want := range []string{
		"repository\x0012345",
		"package\x00true",
		"cve\x00CVE-2024-0001",
	} {
		if !got["fact-1"][want] {
			t.Errorf("missing %q in %v", want, rows)
		}
	}
	for _, want := range []string{
		"repository\x0012345",
		"package\x001000000000000000000000",
		"cve\x009007199254740992",
	} {
		if !got["fact-3"][want] {
			t.Errorf("missing %q in %v", want, rows)
		}
	}
	if len(rows) != 6 {
		t.Fatalf("len(rows) = %d, want 6 (nil and compound scalars yield nothing)", len(rows))
	}
}

// TestSecurityAlertReconciliationKeyRowsSkipIneligible proves tombstones,
// other kinds, and empty identifiers yield no rows (#10875).
func TestSecurityAlertReconciliationKeyRowsSkipIneligible(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID: "tombstone", ScopeID: "scope", GenerationID: "gen",
			FactKind: "security_alert.repository_alert", IsTombstone: true,
			Payload: map[string]any{"repository_id": "acme/app"},
		},
		{
			FactID: "other-kind", ScopeID: "scope", GenerationID: "gen",
			FactKind: "content",
			Payload:  map[string]any{"repository_id": "acme/app"},
		},
		{
			FactID: "empty", ScopeID: "scope", GenerationID: "gen",
			FactKind: "security_alert.repository_alert",
			Payload:  map[string]any{"repository_id": "", "cve_ids": []any{}},
		},
	}
	if rows := securityAlertReconciliationKeyRows(envelopes); len(rows) != 0 {
		t.Fatalf("securityAlertReconciliationKeyRows() = %v, want no rows", rows)
	}
}

// TestRefreshSecurityAlertReconciliationKeysReplacesRows proves refresh
// deletes the batch's rows before inserting the derived keys in the same
// call, so a retyped fact leaves no stale keys (#10875).
func TestRefreshSecurityAlertReconciliationKeysReplacesRows(t *testing.T) {
	t.Parallel()

	database := &relationshipReferenceExecRecorder{}
	err := refreshSecurityAlertReconciliationKeys(context.Background(), database, []facts.Envelope{
		{
			FactID:       "fact-live",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "security_alert.repository_alert",
			Payload:      map[string]any{"repository_id": "acme/app"},
		},
		{
			FactID:       "fact-retyped",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "content",
			Payload:      map[string]any{"repository_id": "acme/app"},
		},
	})
	if err != nil {
		t.Fatalf("refreshSecurityAlertReconciliationKeys() error = %v, want nil", err)
	}
	if got, want := len(database.execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(database.execs[0].query, "DELETE FROM security_alert_reconciliation_keys") {
		t.Fatalf("first exec query = %q, want security key delete", database.execs[0].query)
	}
	if !strings.Contains(database.execs[1].query, "INSERT INTO security_alert_reconciliation_keys") {
		t.Fatalf("second exec query = %q, want security key insert", database.execs[1].query)
	}
}

func TestRefreshSecurityAlertReconciliationKeysDeleteErrorWraps(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("delete boom")
	database := &fakeExecQueryer{execErrors: []error{sentinel}}
	err := refreshSecurityAlertReconciliationKeys(context.Background(), database, []facts.Envelope{
		{
			FactID:       "fact-live",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "security_alert.repository_alert",
			Payload:      map[string]any{"repository_id": "acme/app"},
		},
	})
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "delete security alert reconciliation keys: ") {
		t.Fatalf("refreshSecurityAlertReconciliationKeys() error = %v, want wrapped delete failure", err)
	}
}

// TestSecurityAlertReconciliationKeyRowsStoreVerbatimValues proves padded
// values land in the sidecar untouched: the legacy arms compare exact values
// and the filter side already trims its inputs, so the fact side must not
// normalize (issue #10875). A whitespace-only value can never match a cleaned
// filter, but storing it verbatim keeps the sidecar a pure function of the
// fact instead of reimplementing filter cleaning.
func TestSecurityAlertReconciliationKeyRowsStoreVerbatimValues(t *testing.T) {
	t.Parallel()

	rows := securityAlertReconciliationKeyRows([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload:      map[string]any{"repository_id": "   "},
	}})
	if len(rows) != 1 || rows[0].KeyValue != "   " {
		t.Fatalf("securityAlertReconciliationKeyRows() = %v, want one verbatim row", rows)
	}
}

// TestSecurityAlertReconciliationUnconvergedQueryShape pins the retired-
// backfill guard census to the writer contract: identifier-less facts derive
// zero key rows and must never flag, both covered kinds count, and completed
// databases short-circuit on the marker via CASE (#12922).
func TestSecurityAlertReconciliationUnconvergedQueryShape(t *testing.T) {
	t.Parallel()

	query := factkeys.SecurityAlertReconciliationUnconvergedQuery
	for _, want := range []string{
		"CASE WHEN EXISTS",
		"security_alert_reconciliation_key_backfill_markers",
		"'security_alert.repository_alert', 'reducer_package_consumption_correlation'",
		"jsonb_typeof(f.payload->'repository_id')",
		"jsonb_typeof(f.payload->'package_id')",
		"jsonb_typeof(f.payload->'cve_id')",
		"jsonb_typeof(f.payload->'advisory_id')",
		"jsonb_array_elements(f.payload->'cve_ids')",
		"jsonb_array_elements(f.payload->'ghsa_ids')",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("unconverged query missing %q:\n%s", want, query)
		}
	}
}

func TestCheckRetiredKeyBackfillConvergence(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("db unreachable")

	t.Run("converged returns false/false", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{false}}},
			{rows: [][]any{{false}}},
		}}
		got, err := factkeys.CheckRetiredKeyBackfillConvergence(context.Background(), db)
		if err != nil || got.AlertReconciliationUnconverged || got.RelationshipReferenceUnconverged {
			t.Fatalf("got = (%+v, %v), want false/false nil", got, err)
		}
	})

	t.Run("unconverged flags propagate independently", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{true}}},
			{rows: [][]any{{true}}},
		}}
		got, err := factkeys.CheckRetiredKeyBackfillConvergence(context.Background(), db)
		if err != nil || !got.AlertReconciliationUnconverged || !got.RelationshipReferenceUnconverged {
			t.Fatalf("got = (%+v, %v), want true/true nil", got, err)
		}
	})

	t.Run("wraps alert and relref query, scan, and rows errors", func(t *testing.T) {
		t.Parallel()
		for name, responses := range map[string][]queueFakeRows{
			"alert query":  {{err: sentinel}},
			"alert scan":   {{rows: [][]any{{"not-a-bool"}}}},
			"alert rows":   {{rows: nil, rowErr: sentinel}},
			"relref query": {{rows: [][]any{{false}}}, {err: sentinel}},
			"relref scan":  {{rows: [][]any{{false}}}, {rows: [][]any{{"not-a-bool"}}}},
			"relref rows":  {{rows: [][]any{{false}}}, {rows: nil, rowErr: sentinel}},
		} {
			db := &fakeExecQueryer{queryResponses: responses}
			got, err := factkeys.CheckRetiredKeyBackfillConvergence(context.Background(), db)
			if err == nil || got.AlertReconciliationUnconverged || got.RelationshipReferenceUnconverged {
				t.Fatalf("%s: got = (%+v, %v), want zero status + error", name, got, err)
			}
			if !strings.Contains(name, "scan") && !errors.Is(err, sentinel) {
				t.Fatalf("%s: err = %v, want wrapped %v", name, err, sentinel)
			}
		}
	})
}
