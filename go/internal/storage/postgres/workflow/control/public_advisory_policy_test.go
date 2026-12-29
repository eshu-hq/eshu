// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestReconcilePublicAdvisoryRegistrationsSendsTheProjection pins the #11715
// payload: every element carries the Go-derived projection of the canonical
// configuration text, so migration 368 can store it on rows the 254 fence
// hides from the coordinator. The canonical read runs before the transaction,
// in the same sorted order the payload uses.
func TestReconcilePublicAdvisoryRegistrationsSendsTheProjection(t *testing.T) {
	t.Parallel()

	// The fake returns stand-in canonical text: the test pins that the
	// digest and the interval come from what PostgreSQL returned, not from
	// the raw documents.
	const (
		canonicalA = `{"scan_interval": "2h", "targets": []}`
		canonicalB = `{"targets": []}`
	)
	rawA := strings.Replace(publicAdvisoryOwnedConfiguration, `{"scan_interval":"45m",`, `{"scan_interval":"bogus","scan_interval":"2h",`, 1)
	rawB := strings.Replace(publicAdvisoryOwnedConfiguration, `"scan_interval":"45m",`, ``, 1)
	database := &fakeBeginnerExecQueryer{ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{
			{int64(1), canonicalA, sql.NullString{String: `"2h"`, Valid: true}},
			{int64(2), canonicalB, sql.NullString{}},
		}},
		{Data: [][]any{{int64(3)}}},
	}}}
	store := NewWorkflowControlStore(database)
	instance := func(id, configuration string) workflow.DesiredCollectorInstance {
		return workflow.DesiredCollectorInstance{
			InstanceID: id, CollectorKind: scope.CollectorVulnerabilityIntelligence,
			Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true,
			Configuration: configuration,
		}
	}
	err := store.ReconcilePublicAdvisoryRegistrations(context.Background(), workflow.PublicAdvisoryPolicyReconcile{
		ExpectedRevision: 2, DesiredRevision: 3,
		ExpectedRoleRevision: 1, ExpectedDatabaseIdentity: "00000000-0000-4000-8000-000000000001",
		// Out of order on purpose: the payload and the canonical read sort.
		Instances: []workflow.DesiredCollectorInstance{
			instance("b", rawB),
			instance("a", rawA),
		},
	})
	if err != nil {
		t.Fatalf("ReconcilePublicAdvisoryRegistrations() error = %v", err)
	}
	if len(database.Queries) != 2 || database.Queries[0].Query != pgshared.CanonicalCollectorConfigurationsQuery ||
		database.Queries[1].Query != reconcilePublicAdvisoriesQuery {
		t.Fatalf("queries = %+v, want the canonical read then the v1 reconcile", database.Queries)
	}
	documents, ok := database.Queries[0].Args[0].([]string)
	if !ok || !slices.Equal(documents, []string{rawA, rawB}) {
		t.Fatalf("canonical read documents = %#v, want the raw documents in instance_id order", database.Queries[0].Args[0])
	}
	if !database.committed {
		t.Fatal("reconcile did not commit")
	}

	payload, ok := database.Queries[1].Args[2].(string)
	if !ok {
		t.Fatalf("payload arg = %T, want the encoded JSON text", database.Queries[1].Args[2])
	}
	var elements []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &elements); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	type projection struct {
		ExtensionHosted *bool  `json:"extension_hosted"`
		ScanIntervalNS  *int64 `json:"scan_interval_ns"`
		Version         *int   `json:"version"`
		SourceSHA256    string `json:"source_sha256"`
	}
	want := []struct {
		id        string
		canonical string
		interval  *int64
	}{
		{id: "a", canonical: canonicalA, interval: new(int64(2 * time.Hour))},
		{id: "b", canonical: canonicalB},
	}
	if len(elements) != len(want) {
		t.Fatalf("payload elements = %d, want %d", len(elements), len(want))
	}
	digest := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for i, element := range elements {
		var id string
		if err := json.Unmarshal(element["instance_id"], &id); err != nil || id != want[i].id {
			t.Fatalf("element %d instance_id = %s, want %s", i, element["instance_id"], want[i].id)
		}
		raw, present := element["projection"]
		if !present {
			t.Fatalf("element %s has no projection", id)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatalf("element %s projection: %v", id, err)
		}
		if _, present := fields["scan_interval_ns"]; !present || len(fields) != 4 {
			t.Fatalf("element %s projection keys = %s, want exactly the four keys with scan_interval_ns present", id, raw)
		}
		var got projection
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("element %s projection: %v", id, err)
		}
		if got.Version == nil || *got.Version != pgshared.CollectorInstanceProjectionVersion {
			t.Fatalf("element %s version = %v, want %d", id, got.Version, pgshared.CollectorInstanceProjectionVersion)
		}
		if got.ExtensionHosted == nil || *got.ExtensionHosted {
			t.Fatalf("element %s extension_hosted = %v, want false", id, got.ExtensionHosted)
		}
		if !digest.MatchString(got.SourceSHA256) ||
			got.SourceSHA256 != hex.EncodeToString(pgshared.CollectorInstanceConfigurationSHA256(want[i].canonical)) {
			t.Fatalf("element %s source_sha256 = %q, want the hex digest of the canonical text", id, got.SourceSHA256)
		}
		switch {
		case want[i].interval == nil && got.ScanIntervalNS != nil:
			t.Fatalf("element %s scan_interval_ns = %d, want null when unset", id, *got.ScanIntervalNS)
		case want[i].interval != nil && (got.ScanIntervalNS == nil || *got.ScanIntervalNS != *want[i].interval):
			t.Fatalf("element %s scan_interval_ns = %v, want %d from the canonical last duplicate", id, got.ScanIntervalNS, *want[i].interval)
		}
	}
}

// TestReconcilePublicAdvisoryRegistrationsCanonicalFailureBeginsNothing pins
// that a failed canonical read stops the call before the transaction opens.
func TestReconcilePublicAdvisoryRegistrationsCanonicalFailureBeginsNothing(t *testing.T) {
	t.Parallel()

	database := &fakeBeginnerExecQueryer{ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{}},
	}}}
	store := NewWorkflowControlStore(database)
	err := store.ReconcilePublicAdvisoryRegistrations(context.Background(), workflow.PublicAdvisoryPolicyReconcile{
		ExpectedRevision: 0, DesiredRevision: 1,
		ExpectedRoleRevision: 1, ExpectedDatabaseIdentity: "00000000-0000-4000-8000-000000000001",
		Instances: []workflow.DesiredCollectorInstance{{
			InstanceID: "a", CollectorKind: scope.CollectorVulnerabilityIntelligence,
			Mode: workflow.CollectorModeContinuous, Enabled: true, Configuration: publicAdvisoryOwnedConfiguration,
		}},
	})
	if err == nil {
		t.Fatal("ReconcilePublicAdvisoryRegistrations() error = nil, want the canonical shortfall")
	}
	if len(database.Queries) != 1 || database.committed || database.rolledBack {
		t.Fatalf("after a canonical failure: %d queries, committed=%t rolledBack=%t; want no transaction", len(database.Queries), database.committed, database.rolledBack)
	}
}
