// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	contractfenced "github.com/eshu-hq/eshu/go/internal/contract/model/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	pgfenced "github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

func TestFenceExactAliasOfContractFenced(t *testing.T) {
	t.Parallel()

	shared := contractfenced.Fence{GenerationID: "g1", Token: 3, ObservedAt: testTime}
	acceptShared := func(f contractfenced.Fence) Fence { return f }
	acceptPG := func(f *Fence) *pgfenced.Fence { return f }

	aliased := acceptShared(shared)
	pgPtr := acceptPG(&aliased)
	if !pgPtr.Equal(shared) {
		t.Fatalf("aliased Fence = %+v, want Equal(%+v)", *pgPtr, shared)
	}
	comp := SBOMComponent{Fence: shared, DocumentID: "doc-1", ComponentKey: "k1"}
	alert := ScanningAlert{Fence: aliased, AlertKind: AlertKindCodeScanning, Provider: "github", RepositoryID: "r", AlertKey: "1"}
	run := CICDRun{Fence: *pgPtr, Provider: "github", RunID: "1", RunAttempt: "1"}
	if !comp.Equal(alert.Fence) || !run.Equal(shared) {
		t.Fatalf("embedded Fence fields diverged: comp=%+v alert=%+v run=%+v", comp.Fence, alert.Fence, run.Fence)
	}
}

// TestFenceGenerationAwareOrder pins the #12769 rule: within one generation
// the lease token decides, across generations observed_at decides, then the
// token, then the bytewise greater generation_id.
func TestFenceGenerationAwareOrder(t *testing.T) {
	t1 := testTime.Add(time.Hour)
	for _, tc := range []struct {
		name            string
		incoming, store Fence
		newerOrEqual    bool
		after           bool
	}{
		{
			"newer generation first lease beats older retried generation",
			Fence{GenerationID: "gen-b", Token: 1, ObservedAt: t1},
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime},
			true, true,
		},
		{
			"older generation retry never regresses newer generation",
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime},
			Fence{GenerationID: "gen-b", Token: 1, ObservedAt: t1},
			false, false,
		},
		{
			"cross generation same instant falls back to token",
			Fence{GenerationID: "gen-b", Token: 2, ObservedAt: testTime},
			Fence{GenerationID: "gen-a", Token: 1, ObservedAt: testTime},
			true, true,
		},
		{
			"cross generation same instant lower token loses",
			Fence{GenerationID: "gen-b", Token: 1, ObservedAt: testTime},
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime},
			false, false,
		},
		{
			"cross generation identical instant and token: greater generation wins",
			Fence{GenerationID: "gen-b", Token: 1, ObservedAt: testTime},
			Fence{GenerationID: "gen-a", Token: 1, ObservedAt: testTime},
			true, true,
		},
		{
			"cross generation identical instant and token: lesser generation loses",
			Fence{GenerationID: "gen-a", Token: 1, ObservedAt: testTime},
			Fence{GenerationID: "gen-b", Token: 1, ObservedAt: testTime},
			false, false,
		},
		{
			"same generation stale lease loses despite later clock",
			Fence{GenerationID: "gen-a", Token: 1, ObservedAt: testTime.Add(5 * time.Second)},
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime},
			false, false,
		},
		{
			"same generation retry beats stale lease despite earlier clock",
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime},
			Fence{GenerationID: "gen-a", Token: 1, ObservedAt: testTime.Add(5 * time.Second)},
			true, true,
		},
		{
			"same generation same token later observation wins",
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t1},
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime},
			true, true,
		},
		{
			"same generation replay is equal, not after",
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime},
			Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime},
			true, false,
		},
	} {
		if got := fenceNewerOrEqual(tc.incoming, tc.store); got != tc.newerOrEqual {
			t.Errorf("%s: fenceNewerOrEqual = %v, want %v", tc.name, got, tc.newerOrEqual)
		}
		if got := tc.incoming.After(tc.store); got != tc.after {
			t.Errorf("%s: After = %v, want %v", tc.name, got, tc.after)
		}
	}
}

func TestFenceOrGenerationFillsOnlyBlank(t *testing.T) {
	if got := (Fence{Token: 1}).OrGeneration("g").GenerationID; got != "g" {
		t.Fatalf("blank generation = %q, want the write's", got)
	}
	if got := (Fence{GenerationID: "own", Token: 1}).OrGeneration("g").GenerationID; got != "own" {
		t.Fatalf("set generation = %q, want it kept", got)
	}
}

// TestNormalizeScanningAlertsCrossGenerationWinner proves in-write dedup uses
// the same rule as the SQL guard.
func TestNormalizeScanningAlertsCrossGenerationWinner(t *testing.T) {
	alert := func(f Fence, state string) ScanningAlert {
		return ScanningAlert{Fence: f, AlertKind: AlertKindCodeScanning, Provider: "github", RepositoryID: "r", AlertKey: "1", State: state}
	}
	got, err := normalizeScanningAlerts([]ScanningAlert{
		alert(Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime}, "old"),
		alert(Fence{GenerationID: "gen-b", Token: 1, ObservedAt: testTime.Add(time.Hour)}, "new"),
	}, "gen-b")
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(got) != 1 || got[0].State != "new" {
		t.Fatalf("normalized = %+v, want the newer generation's row", got)
	}
}

// TestNormalizeScanningAlertsCrossGenerationTieIsOrderIndependent proves
// in-write dedup keeps the greater generation for an identical
// (observed_at, token) whatever the input order, so it never flaps.
func TestNormalizeScanningAlertsCrossGenerationTieIsOrderIndependent(t *testing.T) {
	alert := func(gen, state string) ScanningAlert {
		return ScanningAlert{
			Fence:     Fence{GenerationID: gen, Token: 1, ObservedAt: testTime},
			AlertKind: AlertKindCodeScanning, Provider: "github", RepositoryID: "r", AlertKey: "1", State: state,
		}
	}
	for _, in := range [][]ScanningAlert{
		{alert("gen-a", "a"), alert("gen-b", "b")},
		{alert("gen-b", "b"), alert("gen-a", "a")},
	} {
		got, err := normalizeScanningAlerts(in, "gen-b")
		if err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if len(got) != 1 || got[0].State != "b" {
			t.Fatalf("normalized %s first = %+v, want the gen-b row", in[0].GenerationID, got)
		}
	}
}

// TestNormalizeSBOMAndCICDDedupKeepsFencingWinner proves in-write dedup for
// SBOM components, SBOM document replaces, CI/CD runs, and CI/CD deployments
// keeps the fencing winner regardless of input arrival order.
func TestNormalizeSBOMAndCICDDedupKeepsFencingWinner(t *testing.T) {
	t.Parallel()

	older := Fence{GenerationID: "gen-a", Token: 2, ObservedAt: testTime}
	newer := Fence{GenerationID: "gen-b", Token: 1, ObservedAt: testTime.Add(time.Hour)}

	t.Run("sbom components", func(t *testing.T) {
		t.Parallel()
		oldRow := SBOMComponent{Fence: older, DocumentID: "doc-1", ComponentKey: "k1", Version: "1.0.0"}
		newRow := SBOMComponent{Fence: newer, DocumentID: "doc-1", ComponentKey: "k1", Version: "2.0.0"}
		for _, in := range [][]SBOMComponent{{oldRow, newRow}, {newRow, oldRow}} {
			got, err := normalizeSBOMComponents(in, "gen-b")
			if err != nil {
				t.Fatalf("normalizeSBOMComponents: %v", err)
			}
			if len(got) != 1 || got[0].Version != "2.0.0" {
				t.Fatalf("normalizeSBOMComponents(%s first) = %+v, want Version 2.0.0", in[0].Version, got)
			}
		}
	})

	t.Run("sbom document replaces", func(t *testing.T) {
		t.Parallel()
		oldDoc := SBOMDocumentReplace{Fence: older, DocumentID: "doc-1"}
		newDoc := SBOMDocumentReplace{Fence: newer, DocumentID: "doc-1"}
		for _, in := range [][]SBOMDocumentReplace{{oldDoc, newDoc}, {newDoc, oldDoc}} {
			got, err := normalizeSBOMDocuments(in, "gen-b")
			if err != nil {
				t.Fatalf("normalizeSBOMDocuments: %v", err)
			}
			if len(got) != 1 || !got[0].Equal(newer) {
				t.Fatalf("normalizeSBOMDocuments(%s first) = %+v, want newer fence %+v", in[0].GenerationID, got, newer)
			}
		}
	})

	t.Run("cicd runs", func(t *testing.T) {
		t.Parallel()
		oldRun := CICDRun{Fence: older, Provider: "github", RunID: "r1", RunAttempt: "1", Status: "queued"}
		newRun := CICDRun{Fence: newer, Provider: "github", RunID: "r1", RunAttempt: "1", Status: "completed"}
		for _, in := range [][]CICDRun{{oldRun, newRun}, {newRun, oldRun}} {
			got, err := normalizeCICDRuns(in, "gen-b")
			if err != nil {
				t.Fatalf("normalizeCICDRuns: %v", err)
			}
			if len(got) != 1 || got[0].Status != "completed" {
				t.Fatalf("normalizeCICDRuns(%s first) = %+v, want Status completed", in[0].Status, got)
			}
		}
	})

	t.Run("cicd deployments", func(t *testing.T) {
		t.Parallel()
		oldDep := CICDDeployment{Fence: older, Provider: "github", DeploymentID: "d1", Status: "pending"}
		newDep := CICDDeployment{Fence: newer, Provider: "github", DeploymentID: "d1", Status: "success"}
		for _, in := range [][]CICDDeployment{{oldDep, newDep}, {newDep, oldDep}} {
			got, err := normalizeCICDDeployments(in, "gen-b")
			if err != nil {
				t.Fatalf("normalizeCICDDeployments: %v", err)
			}
			if len(got) != 1 || got[0].Status != "success" {
				t.Fatalf("normalizeCICDDeployments(%s first) = %+v, want Status success", in[0].Status, got)
			}
		}
	})
}

// TestFenceWinsSQLShape pins both comparator orders and the strictness.
func TestFenceWinsSQLShape(t *testing.T) {
	orEqual := fenceWinsSQL("s.g", "s.t", "s.o", "i.g", "i.t", "i.o", true)
	for _, want := range []string{
		"coalesce(s.g, '') = i.g",
		"(i.t > s.t OR (i.t = s.t AND i.o >= s.o))",
		"coalesce(s.g, '') <> i.g",
		`(i.o > s.o OR (i.o = s.o AND (i.t > s.t OR (i.t = s.t AND i.g COLLATE "C" > coalesce(s.g, '') COLLATE "C"))))`,
	} {
		if !strings.Contains(orEqual, want) {
			t.Errorf("orEqual predicate lacks %q:\n%s", want, orEqual)
		}
	}
	strict := fenceWinsSQL("s.g", "s.t", "s.o", "i.g", "i.t", "i.o", false)
	if strings.Contains(strict, ">=") || !strings.Contains(strict, "i.o > s.o") || !strings.Contains(strict, "(i.t > s.t OR (i.t = s.t AND i.o > s.o)))") {
		t.Errorf("strict predicate admits an equal fence:\n%s", strict)
	}
	crossGen := `(i.o > s.o OR (i.o = s.o AND (i.t > s.t OR (i.t = s.t AND i.g COLLATE "C" > coalesce(s.g, '') COLLATE "C"))))`
	if !strings.Contains(strict, crossGen) {
		t.Errorf("strict predicate lacks the cross-generation tie-break %q:\n%s", crossGen, strict)
	}
	if !strings.Contains(pruneSBOMDocumentsSQL, "coalesce(t.generation_id, '') <> d.generation_id") {
		t.Errorf("prune lacks the generation-aware guard:\n%s", pruneSBOMDocumentsSQL)
	}
	if del := scanningAlertsSpec.deleteSQL(); !strings.Contains(del, "coalesce(t.generation_id, '') = d.generation_id") ||
		!strings.Contains(del, "AS d(alert_kind, provider, repository_id, alert_key, generation_id, fencing_token_raw, observed_at_raw)") {
		t.Errorf("delete lacks the generation-aware guard:\n%s", del)
	}
}

func TestDeletionRowsCarryFenceGeneration(t *testing.T) {
	rows, err := sbomDeletionRows([]SBOMComponentDeletion{
		{Fence: Fence{Token: 1, ObservedAt: testTime}, DocumentID: "d", ComponentKey: "k"},
		{Fence: Fence{GenerationID: "own", Token: 2, ObservedAt: testTime}, DocumentID: "d", ComponentKey: "j"},
	}, "write-gen")
	if err != nil {
		t.Fatalf("rows: %v", err)
	}
	if rows[0][2] != "write-gen" || rows[1][2] != "own" || len(rows[0]) != len(sbomComponentsSpec.keys)-1+3 {
		t.Fatalf("deletion rows = %v, want generation cells defaulting to the write's", rows)
	}
}

// argsExec records one ExecContext call's arguments.
type argsExec struct{ args []any }

func (e *argsExec) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	e.args = args
	return driverResult(0), nil
}

type driverResult int64

func (r driverResult) LastInsertId() (int64, error) { return 0, nil }
func (r driverResult) RowsAffected() (int64, error) { return int64(r), nil }

// TestTombstoneAndPruneStatementsBindGenerationParameters pins the parameter
// contract between each statement and its bound text[] arguments, so a
// shifted placeholder or a dropped generation column fails hermetically.
func TestTombstoneAndPruneStatementsBindGenerationParameters(t *testing.T) {
	del := scanningAlertsSpec.deleteSQL()
	if !strings.Contains(del, "UNNEST($2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[]) AS d(") ||
		strings.Contains(del, "$9") {
		t.Fatalf("delete placeholders do not match four keys plus three fence cells:\n%s", del)
	}
	if !strings.Contains(del, "d.observed_at_raw::timestamptz >= t.observed_at") {
		t.Fatalf("delete must admit an equal fence so a replayed tombstone converges:\n%s", del)
	}
	if up := scanningAlertsSpec.upsertSQL(); !strings.Contains(up, "EXCLUDED.observed_at >= security_scanning_alerts_current.observed_at") {
		t.Fatalf("upsert must admit an equal fence so a replay converges:\n%s", up)
	}
	if strings.Contains(pruneSBOMDocumentsSQL, ">=") {
		t.Fatalf("prune must require a strictly newer document fence:\n%s", pruneSBOMDocumentsSQL)
	}

	exec := &argsExec{}
	rows := [][]string{append([]string{"code_scanning", "github", "r", "1"}, fenceCells(Fence{Token: 1, ObservedAt: testTime}, "g")...)}
	if _, err := execDeletes(context.Background(), exec, scanningAlertsSpec, "s", rows); err != nil {
		t.Fatal(err)
	}
	if len(exec.args) != 8 {
		t.Fatalf("delete bound %d args, want scope_id plus 7 text[] columns", len(exec.args))
	}
	if got := exec.args[5].(array.StringArray); len(got) != 1 || got[0] != "g" {
		t.Fatalf("generation_id argument = %v, want [g]", got)
	}

	exec = &argsExec{}
	docs := []SBOMDocumentReplace{{Fence: Fence{Token: 1, ObservedAt: testTime}, DocumentID: "d"}}
	if _, err := execSBOMPrune(context.Background(), exec, "s", "g", docs, nil); err != nil {
		t.Fatal(err)
	}
	if len(exec.args) != 7 {
		t.Fatalf("prune bound %d args, want 7", len(exec.args))
	}
	if got := exec.args[2].(array.StringArray); len(got) != 1 || got[0] != "g" {
		t.Fatalf("prune generation_id argument = %v, want [g]", got)
	}
}
