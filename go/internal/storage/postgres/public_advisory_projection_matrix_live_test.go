// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11715 disposable PostgreSQL 18 matrix for the migration 368 reconcile_public_advisories_v1 body under a contracted non-owner coordinator: an upgrade backfill on the same-revision fast path keeps the fingerprint, every authority epoch, and updated_at; the stored fingerprint equals one computed from the projection-less payload; the slow path, an old-binary advance followed by a new tick, a duplicate-key and HTML-character document, and a removal each leave the owned row current; every malformed projection shape raises and writes nothing; a wrong digest and the int64 bounds do not raise and write nothing; and a direct coordinator UPDATE of the owned row's projection still affects zero rows; isolated bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	collectorstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// rawAdvisoryElement renders one payload element the way an older binary
// sends it (no projection) or, with project, the way this binary does, as a
// map so a test can corrupt any projection field.
func (f publicAdvisoryProjectionFixture) rawAdvisoryElement(t *testing.T, instance workflow.DesiredCollectorInstance, project bool) map[string]any {
	t.Helper()
	element := map[string]any{
		"instance_id": instance.InstanceID, "collector_kind": string(instance.CollectorKind),
		"mode": string(instance.Mode), "enabled": instance.Enabled, "bootstrap": instance.Bootstrap,
		"claims_enabled": instance.ClaimsEnabled, "display_name": instance.DisplayName,
		"configuration": json.RawMessage(instance.Configuration),
	}
	if project {
		canonical, err := pgshared.CanonicalizeCollectorConfigurations(f.ctx, SQLDB{DB: f.admin}, []string{instance.Configuration})
		if err != nil {
			t.Fatalf("canonicalize: %v", err)
		}
		encoded, err := json.Marshal(newPublicAdvisoryProjection(canonical[0]))
		if err != nil {
			t.Fatalf("encode projection: %v", err)
		}
		var projection map[string]any
		if err := json.Unmarshal(encoded, &projection); err != nil {
			t.Fatalf("decode projection: %v", err)
		}
		element["projection"] = projection
	}
	return element
}

// rawReconcile calls the function as the coordinator with an exact payload.
func (f publicAdvisoryProjectionFixture) rawReconcile(t *testing.T, expected, desired int64, elements ...any) error {
	t.Helper()
	if elements == nil {
		elements = []any{}
	}
	encoded, err := json.Marshal(elements)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}
	var revision int64
	return f.coordinator.db.QueryRowContext(f.ctx, reconcilePublicAdvisoriesQueryForTest, expected, desired,
		string(encoded), scannerProofPolicyRevision, scannerProofDatabaseIdentity).Scan(&revision)
}

// ownedAuthorityState is everything the projection writes must not disturb,
// plus the projection itself.
type ownedAuthorityState struct {
	projection          projectionState
	updatedAt           time.Time
	desiredRevision     int64
	desiredSHA256       string
	instanceEpoch       int64
	registrationEpoch   int64
	pinnedInstanceEpoch int64
	enabled             bool
}

func (f publicAdvisoryProjectionFixture) ownedState(t *testing.T) ownedAuthorityState {
	t.Helper()
	var state ownedAuthorityState
	if err := f.admin.QueryRowContext(f.ctx, `
SELECT c.updated_at, c.enabled, p.desired_revision, p.desired_sha256,
       (SELECT e.authority_epoch FROM scanner_authority_epochs AS e
        WHERE e.authority_kind = 'collector_instance' AND e.authority_key = jsonb_build_array(c.instance_id)::text),
       r.authority_epoch, r.pinned_collector_instance_epoch
FROM collector_instances AS c, scanner_advisory_desired_policy AS p, scanner_advisory_public_registrations AS r
WHERE c.instance_id = 'osv-owned' AND r.collector_instance_id = c.instance_id`).Scan(
		&state.updatedAt, &state.enabled, &state.desiredRevision, &state.desiredSHA256,
		&state.instanceEpoch, &state.registrationEpoch, &state.pinnedInstanceEpoch); err != nil {
		t.Fatalf("read owned authority state: %v", err)
	}
	state.projection = projectionRow(t, f.ctx, f.admin, "osv-owned")
	return state
}

// payloadFingerprint is the 254 fingerprint over a projection-less payload,
// computed here, not by the function.
func (f publicAdvisoryProjectionFixture) payloadFingerprint(t *testing.T, elements ...any) string {
	t.Helper()
	encoded, err := json.Marshal(elements)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}
	var fingerprint string
	if err := f.admin.QueryRowContext(f.ctx, `
SELECT encode(sha256(convert_to(COALESCE(string_agg(value::text, ',' ORDER BY value->>'instance_id'), ''), 'UTF8')), 'hex')
FROM jsonb_array_elements($1::jsonb) AS desired(value)`, string(encoded)).Scan(&fingerprint); err != nil {
		t.Fatalf("compute fingerprint: %v", err)
	}
	return fingerprint
}

func (f publicAdvisoryProjectionFixture) mustRequireCurrent(t *testing.T, label string, interval time.Duration) {
	t.Helper()
	row := projectionRow(t, f.ctx, f.admin, "osv-owned")
	if !row.current || row.hosted.Bool || row.intervalNS.Int64 != int64(interval) || row.version.Int64 != collectorstore.CollectorInstanceProjectionVersion {
		t.Fatalf("%s: owned projection = %+v, want current with interval %s", label, row, interval)
	}
}

func TestPublicAdvisoryProjectionUpgradeBackfillAndMixedVersionLive(t *testing.T) {
	f := newPublicAdvisoryProjectionFixture(t)
	owned := publicAdvisoryOwnedInstance(t, publicAdvisoryOwnedConfiguration)

	// (a) An instance adopted by an older binary, which sends no projection.
	if err := f.rawReconcile(t, 0, 1, f.rawAdvisoryElement(t, owned, false)); err != nil {
		t.Fatalf("projection-less adopt: %v", err)
	}
	legacy := f.ownedState(t)
	if legacy.projection.current || legacy.projection.hosted.Valid {
		t.Fatalf("projection-less adopt wrote a projection: %+v", legacy.projection)
	}
	// (b) The stored fingerprint is the one the projection-less payload makes.
	if want := f.payloadFingerprint(t, f.rawAdvisoryElement(t, owned, false)); legacy.desiredSHA256 != want {
		t.Fatalf("stored fingerprint = %s, want %s from the projection-less payload", legacy.desiredSHA256, want)
	}
	f.reconcileAdvisories(t, 0, 1, owned)
	backfilled := f.ownedState(t)
	f.mustRequireCurrent(t, "fast-path backfill", 45*time.Minute)
	backfilled.projection, legacy.projection = projectionState{}, projectionState{}
	if backfilled != legacy {
		t.Fatalf("fast-path backfill changed authority state:\nbefore %+v\nafter  %+v", legacy, backfilled)
	}
	if repair, err := f.store.RepairCollectorInstanceProjections(f.ctx); err != nil || repair != (workflow.CollectorInstanceProjectionRepair{}) {
		t.Fatalf("repair after the backfill = %+v, %v; want nothing to repair", repair, err)
	}

	// (c) A configuration change through this binary is current at once.
	changed := publicAdvisoryOwnedInstance(t, strings.Replace(publicAdvisoryOwnedConfiguration, `"45m"`, `"3h"`, 1))
	f.reconcileAdvisories(t, 1, 2, changed)
	f.mustRequireCurrent(t, "slow path", 3*time.Hour)

	// (d) An older binary advances the revision; this binary's next tick
	// repairs the row on the fast path without an epoch bump.
	advanced := publicAdvisoryOwnedInstance(t, strings.Replace(publicAdvisoryOwnedConfiguration, `"45m"`, `"4h"`, 1))
	if err := f.rawReconcile(t, 2, 3, f.rawAdvisoryElement(t, advanced, false)); err != nil {
		t.Fatalf("projection-less advance: %v", err)
	}
	stale := f.ownedState(t)
	if stale.projection.current {
		t.Fatal("projection stayed current across a projection-less configuration change")
	}
	f.reconcileAdvisories(t, 2, 3, advanced)
	f.mustRequireCurrent(t, "repair after an old-binary advance", 4*time.Hour)
	if after := f.ownedState(t); after.instanceEpoch != stale.instanceEpoch || after.registrationEpoch != stale.registrationEpoch ||
		after.desiredSHA256 != stale.desiredSHA256 {
		t.Fatalf("new tick after an old advance bumped authority state: before %+v after %+v", stale, after)
	}

	// (h) A duplicate key and HTML-escapable characters: the canonical text,
	// not the raw text, carries the digest and the last duplicate's interval.
	duplicate := publicAdvisoryOwnedInstance(t, strings.Replace(publicAdvisoryOwnedConfiguration,
		`{"scan_interval":"45m",`, `{"scan_interval":"45m", "scan_interval":"2h","note":"a<b&c>",`, 1))
	f.reconcileAdvisories(t, 3, 4, duplicate)
	f.mustRequireCurrent(t, "duplicate-key document", 2*time.Hour)

	// (i) Removal deactivates the owned row and keeps its projection current.
	f.reconcileAdvisories(t, 4, 5)
	removed := f.ownedState(t)
	if removed.enabled || !removed.projection.current {
		t.Fatalf("after removal: enabled=%t projection=%+v, want a disabled current row", removed.enabled, removed.projection)
	}
}

func TestPublicAdvisoryProjectionRefusesMalformedAndWritesNothingLive(t *testing.T) {
	f := newPublicAdvisoryProjectionFixture(t)
	owned := publicAdvisoryOwnedInstance(t, publicAdvisoryOwnedConfiguration)
	if err := f.rawReconcile(t, 0, 1, f.rawAdvisoryElement(t, owned, false)); err != nil {
		t.Fatalf("projection-less adopt: %v", err)
	}
	before := f.ownedState(t)

	withProjection := func(mutate func(map[string]any)) map[string]any {
		element := f.rawAdvisoryElement(t, owned, true)
		mutate(element["projection"].(map[string]any))
		return element
	}
	const projectionInvalid = "public advisory instance projection invalid"
	cases := map[string]struct {
		element any
		message string
	}{
		"non-object element": {element: 5, message: "public advisory instance invalid"},
		"string element":     {element: "projection", message: "public advisory instance invalid"},
		"projection null":    {element: func() map[string]any { e := f.rawAdvisoryElement(t, owned, false); e["projection"] = nil; return e }(), message: projectionInvalid},
		"projection array": {element: func() map[string]any {
			e := f.rawAdvisoryElement(t, owned, false)
			e["projection"] = []any{1}
			return e
		}(), message: projectionInvalid},
		"extra key":                {element: withProjection(func(p map[string]any) { p["scan_interval"] = "45m" }), message: projectionInvalid},
		"hosted missing":           {element: withProjection(func(p map[string]any) { delete(p, "extension_hosted") }), message: projectionInvalid},
		"hosted string":            {element: withProjection(func(p map[string]any) { p["extension_hosted"] = "false" }), message: projectionInvalid},
		"version missing":          {element: withProjection(func(p map[string]any) { delete(p, "version") }), message: projectionInvalid},
		"version string":           {element: withProjection(func(p map[string]any) { p["version"] = "1" }), message: projectionInvalid},
		"version fraction":         {element: withProjection(func(p map[string]any) { p["version"] = 1.5 }), message: projectionInvalid},
		"version negative":         {element: withProjection(func(p map[string]any) { p["version"] = -1 }), message: projectionInvalid},
		"digest short":             {element: withProjection(func(p map[string]any) { p["source_sha256"] = "abc" }), message: projectionInvalid},
		"digest upper case":        {element: withProjection(func(p map[string]any) { p["source_sha256"] = strings.ToUpper(p["source_sha256"].(string)) }), message: projectionInvalid},
		"digest number":            {element: withProjection(func(p map[string]any) { p["source_sha256"] = 1 }), message: projectionInvalid},
		"interval string":          {element: withProjection(func(p map[string]any) { p["scan_interval_ns"] = "2700000000000" }), message: projectionInvalid},
		"interval fraction":        {element: withProjection(func(p map[string]any) { p["scan_interval_ns"] = 1.5 }), message: projectionInvalid},
		"interval above int64":     {element: withProjection(func(p map[string]any) { p["scan_interval_ns"] = json.Number("9223372036854775808") }), message: projectionInvalid},
		"interval below int64":     {element: withProjection(func(p map[string]any) { p["scan_interval_ns"] = json.Number("-9223372036854775809") }), message: projectionInvalid},
		"interval twenty digits":   {element: withProjection(func(p map[string]any) { p["scan_interval_ns"] = json.Number("10000000000000000000") }), message: projectionInvalid},
		"interval boolean":         {element: withProjection(func(p map[string]any) { p["scan_interval_ns"] = true }), message: projectionInvalid},
		"projection on an advance": {element: withProjection(func(p map[string]any) { p["version"] = "x" }), message: projectionInvalid},
	}
	for name, tc := range cases {
		expected, desired := int64(0), int64(1)
		if name == "projection on an advance" {
			expected, desired = 1, 2
		}
		err := f.rawReconcile(t, expected, desired, tc.element)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "P0001" || pgErr.Message != tc.message {
			t.Fatalf("%s: err = %v, want P0001 %q", name, err, tc.message)
		}
		if after := f.ownedState(t); after != before {
			t.Fatalf("%s: a refused call changed state:\nbefore %+v\nafter  %+v", name, before, after)
		}
	}

	// (f) A wrong digest, and both int64 bounds, are well formed: the call
	// succeeds and writes nothing, since no stored configuration hashes to
	// the digest sent.
	for name, mutate := range map[string]func(map[string]any){
		"wrong digest": func(p map[string]any) { p["source_sha256"] = strings.Repeat("0", 64) },
		"int64 max": func(p map[string]any) {
			p["source_sha256"] = strings.Repeat("1", 64)
			p["scan_interval_ns"] = json.Number("9223372036854775807")
		},
		"int64 min": func(p map[string]any) {
			p["source_sha256"] = strings.Repeat("2", 64)
			p["scan_interval_ns"] = json.Number("-9223372036854775808")
		},
	} {
		if err := f.rawReconcile(t, 0, 1, withProjection(mutate)); err != nil {
			t.Fatalf("%s: err = %v, want a well-formed call", name, err)
		}
		if after := f.ownedState(t); after != before {
			t.Fatalf("%s: wrote state:\nbefore %+v\nafter  %+v", name, before, after)
		}
	}

	// (g) The fence still drops the coordinator's own write to the owned row.
	result, err := f.coordinator.db.ExecContext(f.ctx, `UPDATE collector_instances
SET extension_hosted = FALSE, scan_interval_ns = 1, projection_version = 1 WHERE instance_id = 'osv-owned'`)
	if err != nil {
		t.Fatalf("direct coordinator update: %v", err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 0 {
		t.Fatalf("direct coordinator update affected %d rows, %v; want the fence to drop it", affected, err)
	}
	if after := f.ownedState(t); after != before {
		t.Fatalf("direct coordinator update changed state:\nbefore %+v\nafter  %+v", before, after)
	}
}
