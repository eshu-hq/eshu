// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestIncidentRuntimeGrantAppliesBeforeLimit is the #11852 regression: the
// CI/CD-by-image-ref and Kubernetes runtime reads filtered by the caller's
// repository grant AFTER the SQL LIMIT, so 26 out-of-grant rows sorting ahead
// of an in-grant row hid it from a scoped caller (a false "missing" slot).
// The grant predicate must apply BEFORE the limit, so a scoped caller sees
// the in-grant row.
//
// The fake below emulates Postgres row-for-row: it applies the LIMIT to the
// rows the bound arguments select. Before the fix the store binds no grant
// arguments, so the limit fills with the 26 out-of-grant rows and the
// in-grant row never reaches the Go filter. After the fix the store binds
// $N::text[] grant arrays and the fake applies the grant predicate first,
// mirroring the sibling CI/CD and Kubernetes store predicates.
func TestIncidentRuntimeGrantAppliesBeforeLimit(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	const imageRef = "registry.example/app:latest"
	const digest = "sha256:abc123"

	kubeRows := make([][]driver.Value, 0, 27)
	for i := 0; i < 26; i++ {
		factID := fmt.Sprintf("kube-%02d", i)
		kubeRows = append(kubeRows, []driver.Value{
			factID, fmt.Sprintf("cluster:other-%02d", i), "g", "derived", "", factID, observedAt, "1.0.0",
			[]byte(fmt.Sprintf(`{"cluster_id":"c%d","image_ref":%q,"source_digest":%q,"outcome":"exact"}`, i, imageRef, digest)),
		})
	}
	kubeRows = append(kubeRows, []driver.Value{
		"kube-26", "cluster:granted", "g", "derived", "", "kube-26", observedAt, "1.0.0",
		[]byte(fmt.Sprintf(`{"cluster_id":"granted","image_ref":%q,"source_digest":%q,"outcome":"exact"}`, imageRef, digest)),
	})

	cicdRows := make([][]driver.Value, 0, 27)
	for i := 0; i < 26; i++ {
		factID := fmt.Sprintf("run-%02d", i)
		cicdRows = append(cicdRows, []driver.Value{
			factID, fmt.Sprintf("ci:scope-%02d", i), "g", "derived", "", factID, observedAt, "1.0.0",
			[]byte(fmt.Sprintf(`{"repository_id":"repo-other-%02d","commit_sha":"aaa","image_ref":%q,"outcome":"exact"}`, i, imageRef)),
		})
	}
	cicdRows = append(cicdRows, []driver.Value{
		"run-26", "ci:scope-granted", "g", "derived", "", "run-26", observedAt, "1.0.0",
		[]byte(fmt.Sprintf(`{"repository_id":"repo-granted","commit_sha":"zzz","image_ref":%q,"outcome":"exact"}`, imageRef)),
	})

	t.Run("kubernetes", func(t *testing.T) {
		t.Parallel()

		db := openGrantPrelimitIncidentTestDB(t, "reducer_kubernetes_correlation", kubeRows)
		got, err := NewStore(db).readIncidentKubernetesCorrelations(
			scopedRuntimeContext(nil, []string{"cluster:granted"}),
			incidentContainerImageIdentity{Digest: digest, ImageRef: imageRef},
		)
		if err != nil {
			t.Fatalf("readIncidentKubernetesCorrelations() error = %v", err)
		}
		if len(got) != 1 || got[0].FactID != "kube-26" {
			ids := make([]string, 0, len(got))
			for _, c := range got {
				ids = append(ids, c.FactID)
			}
			t.Fatalf("scoped kubernetes correlations = %v, want exactly [kube-26]: the grant must filter before LIMIT 26", ids)
		}

		unscoped, err := NewStore(db).readIncidentKubernetesCorrelations(
			context.Background(),
			incidentContainerImageIdentity{Digest: digest, ImageRef: imageRef},
		)
		if err != nil {
			t.Fatalf("unscoped readIncidentKubernetesCorrelations() error = %v", err)
		}
		if len(unscoped) != 26 {
			t.Fatalf("unscoped kubernetes correlations = %d rows, want 26 (LIMIT window unchanged)", len(unscoped))
		}
	})

	t.Run("cicd by image ref", func(t *testing.T) {
		t.Parallel()

		db := openGrantPrelimitIncidentTestDB(t, "reducer_ci_cd_run_correlation", cicdRows)
		got, err := NewStore(db).readIncidentCICDRunCorrelations(
			scopedRuntimeContext([]string{"repo-granted"}, nil),
			incidentContainerImageIdentity{ImageRef: imageRef},
		)
		if err != nil {
			t.Fatalf("readIncidentCICDRunCorrelations() error = %v", err)
		}
		if len(got) != 1 || got[0].FactID != "run-26" {
			ids := make([]string, 0, len(got))
			for _, c := range got {
				ids = append(ids, c.FactID)
			}
			t.Fatalf("scoped ci/cd correlations = %v, want exactly [run-26]: the grant must filter before LIMIT 26", ids)
		}

		unscoped, err := NewStore(db).readIncidentCICDRunCorrelations(
			context.Background(),
			incidentContainerImageIdentity{ImageRef: imageRef},
		)
		if err != nil {
			t.Fatalf("unscoped readIncidentCICDRunCorrelations() error = %v", err)
		}
		if len(unscoped) != 26 {
			t.Fatalf("unscoped ci/cd correlations = %d rows, want 26 (LIMIT window unchanged)", len(unscoped))
		}
	})
}

// grantPrelimitIncidentDriver emulates Postgres for the two #11852 runtime
// reads: it applies the caller's grant predicate BEFORE the LIMIT, but only
// when the store binds $N::text[] grant arrays. Calls that bind no grant
// array (the pre-fix shape) get the raw LIMIT window, exactly as Postgres
// serves it today. Grant sets arrive as Postgres array literals ("{}",
// "{repo-a,repo-b}"); an absent or empty set reads as unscoped passthrough,
// matching the COALESCE(cardinality(...), 0) = 0 guard in the fixed SQL.
type grantPrelimitIncidentDriver struct {
	factKind string
	rows     [][]driver.Value
}

var grantPrelimitIncidentDriverSeq uint64

func openGrantPrelimitIncidentTestDB(t *testing.T, factKind string, rows [][]driver.Value) *sql.DB {
	t.Helper()

	name := fmt.Sprintf("incident-grant-prelimit-test-%d", atomic.AddUint64(&grantPrelimitIncidentDriverSeq, 1))
	sql.Register(name, &grantPrelimitIncidentDriver{factKind: factKind, rows: rows})
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (d *grantPrelimitIncidentDriver) Open(string) (driver.Conn, error) {
	return &grantPrelimitIncidentConn{factKind: d.factKind, rows: d.rows}, nil
}

type grantPrelimitIncidentConn struct {
	factKind string
	rows     [][]driver.Value
}

func (c *grantPrelimitIncidentConn) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("Prepare not implemented")
}

func (c *grantPrelimitIncidentConn) Close() error { return nil }

func (c *grantPrelimitIncidentConn) Begin() (driver.Tx, error) {
	return nil, fmt.Errorf("Begin not implemented")
}

func (c *grantPrelimitIncidentConn) QueryContext(
	_ context.Context,
	query string,
	args []driver.NamedValue,
) (driver.Rows, error) {
	if !strings.Contains(query, c.factKind) {
		return nil, fmt.Errorf("unexpected grant-prelimit query for %s: %s", c.factKind, query)
	}
	limit := 0
	var grantSets []map[string]struct{}
	sawGrantArg := false
	for _, arg := range args {
		if n, ok := arg.Value.(int64); ok && limit == 0 {
			limit = int(n)
			continue
		}
		if set, ok := resolveGrantPrelimitSet(arg.Value); ok {
			sawGrantArg = true
			grantSets = append(grantSets, set)
		}
	}
	// Rows are stored in fact_id order, matching ORDER BY fact.fact_id ASC.
	matched := make([][]driver.Value, 0, len(c.rows))
	for _, row := range c.rows {
		if sawGrantArg && !grantPrelimitRowAllowed(c.factKind, row, grantSets) {
			continue
		}
		matched = append(matched, row)
	}
	if limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}
	return &incidentContextStoreRows{columns: incidentContextFactColumns(), rows: matched}, nil
}

// resolveGrantPrelimitSet decodes one bound $N::text[] argument into its id
// set. The second return reports whether the argument was a grant array at
// all; plain string parameters (digests, image refs) return false.
func resolveGrantPrelimitSet(value driver.Value) (map[string]struct{}, bool) {
	if valuer, ok := value.(driver.Valuer); ok {
		resolved, err := valuer.Value()
		if err != nil {
			return nil, false
		}
		value = resolved
	}
	var raw string
	switch v := value.(type) {
	case nil:
		return map[string]struct{}{}, true
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return nil, false
	}
	if !strings.HasPrefix(raw, "{") || !strings.HasSuffix(raw, "}") {
		return nil, false
	}
	set := map[string]struct{}{}
	for _, id := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(raw, "{"), "}"), ",") {
		id = strings.Trim(strings.Trim(id, `"`), " ")
		if id != "" {
			set[id] = struct{}{}
		}
	}
	return set, true
}

// grantPrelimitRowAllowed mirrors the fixed SQL predicate: a row passes when
// every bound grant array is empty (the unscoped passthrough) or when the
// row's grant key appears in its paired set. Pairing is positional, the way
// the store binds the arrays: grantSets[0] is the repository array,
// grantSets[1] the scope array. The CI/CD read pairs the payload
// repository_id with the repository array and the fact scope with the scope
// array, so a store binding-order swap fails instead of silently passing;
// the Kubernetes read keys the fact scope against either array, exactly as
// its SQL does.
func grantPrelimitRowAllowed(factKind string, row []driver.Value, grantSets []map[string]struct{}) bool {
	bound := false
	for _, set := range grantSets {
		if len(set) > 0 {
			bound = true
			break
		}
	}
	if !bound {
		return true
	}
	var repoSet, scopeSet map[string]struct{}
	if len(grantSets) > 0 {
		repoSet = grantSets[0]
	}
	if len(grantSets) > 1 {
		scopeSet = grantSets[1]
	}
	scopeID, _ := row[1].(string)
	if factKind == "reducer_ci_cd_run_correlation" {
		var payload map[string]any
		switch p := row[8].(type) {
		case []byte:
			_ = json.Unmarshal(p, &payload)
		case string:
			_ = json.Unmarshal([]byte(p), &payload)
		}
		if repoID, _ := payload["repository_id"].(string); repoID != "" {
			if _, ok := repoSet[repoID]; ok {
				return true
			}
		}
		if _, ok := scopeSet[scopeID]; ok {
			return true
		}
		return false
	}
	if _, ok := repoSet[scopeID]; ok {
		return true
	}
	if _, ok := scopeSet[scopeID]; ok {
		return true
	}
	return false
}

func TestGrantPrelimitRowAllowedPairsArraysPositionally(t *testing.T) {
	t.Parallel()

	row := []driver.Value{
		"fact-1", "ci:scope-a", "g", "derived", "u", "run-a", time.Now(), "1.0.0",
		[]byte(`{"repository_id":"repo-a"}`),
	}
	cicd := "reducer_ci_cd_run_correlation"
	repoFirst := []map[string]struct{}{{"repo-a": {}}, {"other-scope": {}}}
	if !grantPrelimitRowAllowed(cicd, row, repoFirst) {
		t.Fatalf("correctly paired grants must admit the row")
	}
	swapped := []map[string]struct{}{{"other-scope": {}}, {"repo-a": {}}}
	if grantPrelimitRowAllowed(cicd, row, swapped) {
		t.Fatalf("swapped repo/scope grant arrays must not admit the row")
	}
}
