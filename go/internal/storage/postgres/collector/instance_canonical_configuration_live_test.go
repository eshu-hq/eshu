// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11722 disposable PostgreSQL 18 proof that workflow.CanonicalCollectorConfiguration equals what jsonb stores for every corpus document (duplicate and case-variant keys, nested and in-array duplicates, escaped-equal keys, key ordering by length then bytes): the stored text is identical whether the raw or the canonical document is written, its token stream equals the canonical one, the recorded corpus text matches the live server, and the status reader's ExtensionHosted flag equals activation.IsConfiguration on the canonical document; isolated bootstrapped schema per test
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
)

type canonicalConfigurationRow struct {
	Name                          string `json:"name"`
	Raw                           string `json:"raw"`
	Canonical                     string `json:"canonical"`
	Stored                        string `json:"stored"`
	NumberLiteralsRewrittenByJSON bool   `json:"number_literals_rewritten_by_jsonb"`
}

func loadCanonicalConfigurationCorpus(t *testing.T) []canonicalConfigurationRow {
	t.Helper()
	data, err := os.ReadFile("../../../workflow/testdata/canonical_configuration_corpus.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var doc struct {
		Rows []canonicalConfigurationRow `json:"rows"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode corpus: %v", err)
	}
	if len(doc.Rows) == 0 {
		t.Fatal("corpus has no rows")
	}
	return doc.Rows
}

// jsonTokenStream flattens a JSON document into its decoder token sequence.
func jsonTokenStream(t *testing.T, text string) []string {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	var tokens []string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return tokens
		}
		if err != nil {
			t.Fatalf("tokenize %q: %v", text, err)
		}
		tokens = append(tokens, fmt.Sprintf("%T:%v", token, token))
	}
}

// writeCanonicalConfigurationInstances persists instances through the production
// reconcile path when the strict desired-instance validator admits every one.
// A document it rejects (a malformed activation document, for example) never
// reaches jsonb in production, but the stored-text contract still covers it, so
// those rows run the same upsert statement the store runs, directly.
const canonicalTestUpsertQuery = `
INSERT INTO collector_instances (
    instance_id, collector_kind, mode, enabled, bootstrap, claims_enabled,
    display_name, configuration, last_observed_at, deactivated_at,
    created_at, updated_at, extension_hosted, scan_interval_ns,
    projection_version, projection_source_sha256
) VALUES (
    $1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8::jsonb, $9::timestamptz,
    CASE WHEN $4 THEN NULL ELSE $9::timestamptz END,
    $9::timestamptz, $9::timestamptz,
    $10::boolean, $11::bigint, $12::integer, $13::bytea
)
ON CONFLICT (instance_id) DO UPDATE
SET collector_kind = EXCLUDED.collector_kind,
    mode = EXCLUDED.mode,
    enabled = EXCLUDED.enabled,
    bootstrap = EXCLUDED.bootstrap,
    claims_enabled = EXCLUDED.claims_enabled,
    display_name = EXCLUDED.display_name,
    configuration = EXCLUDED.configuration,
    last_observed_at = EXCLUDED.last_observed_at,
    deactivated_at = EXCLUDED.deactivated_at,
    updated_at = EXCLUDED.updated_at,
    extension_hosted = EXCLUDED.extension_hosted,
    scan_interval_ns = EXCLUDED.scan_interval_ns,
    projection_version = EXCLUDED.projection_version,
    projection_source_sha256 = EXCLUDED.projection_source_sha256`

func writeCanonicalConfigurationInstances(
	t *testing.T,
	f *terminalFailureLiveFixture,
	store *workflowcontrol.WorkflowControlStore,
	instances []workflow.DesiredCollectorInstance,
) {
	t.Helper()
	valid := true
	for _, instance := range instances {
		if instance.Validate() != nil {
			valid = false
		}
	}
	if valid {
		if err := store.ReconcileCollectorInstances(f.ctx, f.asOf, instances); err != nil {
			t.Fatalf("ReconcileCollectorInstances() error = %v", err)
		}
		return
	}
	// The raw document still goes to $8 so jsonb, not Go, does the
	// normalization this proof is about. The projection columns ($10-$13) are
	// bound as ReconcileCollectorInstances binds them, which keeps the row
	// shaped like a production write for readers of those columns
	// (terminal_failure_projected.go). No assertion here reads them:
	// the status reader recomputes the projection from configuration, so this
	// test would not fail if the bound values changed.
	materialized := make([]workflow.CollectorInstance, 0, len(instances))
	documents := make([]string, 0, len(instances))
	for _, instance := range instances {
		m := instance.Materialize(f.asOf)
		materialized = append(materialized, m)
		documents = append(documents, m.Configuration)
	}
	canonical, err := canonicalizeCollectorConfigurations(f.ctx, pgshared.SQLDB{DB: f.database}, documents)
	if err != nil {
		t.Fatalf("canonicalizeCollectorConfigurations() error = %v", err)
	}
	for i, m := range materialized {
		projection := deriveCollectorInstanceProjection(canonical[i].Text, canonical[i].ScanInterval)
		f.exec(canonicalTestUpsertQuery, m.InstanceID, string(m.CollectorKind), string(m.Mode), m.Enabled,
			m.Bootstrap, m.ClaimsEnabled, m.DisplayName, m.Configuration, m.LastObservedAt,
			projection.ExtensionHosted, projection.ScanIntervalNanoseconds(),
			CollectorInstanceProjectionVersion, collectorInstanceConfigurationSHA256(canonical[i].Text))
	}
}

func TestCanonicalConfigurationMatchesPostgresJSONBLive(t *testing.T) {
	f := newTerminalFailureLiveFixture(t, "canonical_configuration")
	store := workflowcontrol.NewWorkflowControlStore(pgshared.SQLDB{DB: f.database})
	var serverVersion string
	if err := f.database.QueryRowContext(f.ctx, "SHOW server_version").Scan(&serverVersion); err != nil {
		t.Fatalf("read server_version: %v", err)
	}
	t.Logf("PostgreSQL server_version = %s", serverVersion)

	for _, row := range loadCanonicalConfigurationCorpus(t) {
		canonical, _, err := workflow.CanonicalCollectorConfiguration(row.Raw)
		if err != nil {
			t.Fatalf("%s: CanonicalCollectorConfiguration() error = %v", row.Name, err)
		}
		if canonical != row.Canonical {
			t.Fatalf("%s: canonical = %s, corpus canonical = %s", row.Name, canonical, row.Canonical)
		}
		desired := func(id, configuration string) workflow.DesiredCollectorInstance {
			return workflow.DesiredCollectorInstance{
				InstanceID: id, CollectorKind: scope.CollectorKind("scorecard"), Mode: workflow.CollectorModeScheduled,
				Enabled: true, ClaimsEnabled: true, Configuration: configuration,
			}
		}
		writeCanonicalConfigurationInstances(t, f, store, []workflow.DesiredCollectorInstance{
			desired("canon-raw", row.Raw), desired("canon-canonical", canonical),
		})

		listed, err := store.ListCollectorInstances(f.ctx)
		if err != nil {
			t.Fatalf("%s: ListCollectorInstances() error = %v", row.Name, err)
		}
		stored := map[string]string{}
		for _, instance := range listed {
			stored[instance.InstanceID] = instance.Configuration
		}
		rawStored, canonStored := stored["canon-raw"], stored["canon-canonical"]
		if rawStored == "" || canonStored == "" {
			t.Fatalf("%s: listed instances = %v, want both rows", row.Name, stored)
		}
		if rawStored != canonStored {
			t.Errorf("%s: stored text differs by input: raw %s, canonical %s", row.Name, rawStored, canonStored)
		}
		if rawStored != row.Stored {
			t.Errorf("%s: stored text = %s, corpus recorded %s", row.Name, rawStored, row.Stored)
		}
		if !row.NumberLiteralsRewrittenByJSON {
			if got, want := jsonTokenStream(t, canonical), jsonTokenStream(t, rawStored); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: canonical tokens %v, stored tokens %v", row.Name, got, want)
			}
		}

		summaries, err := statusstore.ListCoordinatorCollectorInstances(f.ctx, pgshared.SQLDB{DB: f.database})
		if err != nil {
			t.Fatalf("%s: listCoordinatorCollectorInstances() error = %v", row.Name, err)
		}
		hosted := map[string]bool{}
		for _, summary := range summaries {
			hosted[summary.InstanceID] = summary.ExtensionHosted
		}
		want := activation.IsConfiguration(canonical)
		for _, id := range []string{"canon-raw", "canon-canonical"} {
			if got, ok := hosted[id]; !ok || got != want {
				t.Errorf("%s: %s ExtensionHosted = %v (present %v), want activation.IsConfiguration(canonical) = %v",
					row.Name, id, got, ok, want)
			}
		}
	}
}
