// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	metricdata "go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

// TestTFStateOverlayTextsDerive is the hermetic shape guard for the
// #10006 overlay texts: every active text the Terraform drift overlay
// runs must derive a base text through the shared helper, binding the
// candidate base generation ids at a placeholder the active text leaves
// unused. A future edit that breaks the shape (renamed alias, dropped
// active predicate, reused placeholder) fails here instead of failing
// closed at runtime.
func TestTFStateOverlayTextsDerive(t *testing.T) {
	t.Parallel()

	active := []struct {
		name       string
		text       string
		scopeParam int
	}{
		{"canonical", tfstate.ActiveTerraformBackendCanonicalQuery, 1},
		{"backend_facts", tfstate.ActiveTerraformBackendFactsQuery, 2},
		{"terragrunt", tfstate.ActiveTerragruntRemoteStateFactsQuery, 2},
		{"local_candidates", tfstate.ActiveTerraformStateLocalCandidateFactsQuery, 2},
		{"filtered_backends", tfstate.ActiveTerraformBackendFactsByFilterQuery, 2},
		{"filtered_terragrunt", tfstate.ActiveTerragruntRemoteStateFactsByFilterQuery, 2},
		{"config", tfstate.ActiveConfigResourcesForOverlayQuery, 2},
		{"modules", tfstate.ActiveModuleCallsForOverlayQuery, 2},
	}
	for _, tc := range active {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base, err := deriveDeltaOverlayBaseQuery(tc.text, tc.scopeParam)
			if err != nil {
				t.Fatalf("deriveDeltaOverlayBaseQuery(%s) error = %v", tc.name, err)
			}
			for _, fragment := range []string{
				"active_delta",
				"generation.activated_at IS NOT NULL",
				fmt.Sprintf("fact.generation_id = ANY($%d::text[])", tc.scopeParam),
			} {
				if !strings.Contains(base, fragment) {
					t.Errorf("derived %s base query missing %q", tc.name, fragment)
				}
			}
			if strings.Contains(base, "scope.active_generation_id = fact.generation_id") {
				t.Errorf("derived %s base query still carries the active scope join", tc.name)
			}
		})
	}
}

// TestDeltaOverlayTerraformBackendCanonicalShape verifies that the #11901
// canonical overlay query preserves deriveDeltaOverlayBaseQuery's exact shape
// contract while constraining repo_local_paths by (scope_id, generation_id) and
// pre-joining backend_with_path before the outer fact_records arm.
func TestDeltaOverlayTerraformBackendCanonicalShape(t *testing.T) {
	t.Parallel()

	active := tfstate.ActiveTerraformBackendCanonicalQuery
	if got := countDeltaOverlayFactBranches(active); got != 1 {
		t.Fatalf("countDeltaOverlayFactBranches(active) = %d, want 1", got)
	}
	if placeholderUsed(active, 1) {
		t.Fatalf("active query must leave $1 unbound")
	}
	if strings.Contains(active, "active_delta") {
		t.Fatalf("active query must not reference active_delta")
	}
	base, err := deriveDeltaOverlayBaseQuery(active, 1)
	if err != nil {
		t.Fatalf("deriveDeltaOverlayBaseQuery() error = %v", err)
	}
	for _, fragment := range []string{
		"WITH backend_generations AS MATERIALIZED (",
		"repo_local_paths AS MATERIALIZED (",
		"SELECT DISTINCT scope_id, generation_id",
		"repository.scope_id = bg.scope_id",
		"repository.generation_id = bg.generation_id",
		"backend_with_path AS MATERIALIZED (",
		"FROM backend_with_path AS backend",
		"JOIN fact_records AS backend_fact",
		"active_delta",
		"fact.generation_id = ANY($1::text[])",
	} {
		if !strings.Contains(base, fragment) {
			t.Errorf("derived base query missing %q", fragment)
		}
	}
	for _, tc := range []struct {
		name string
		sql  string
	}{
		{"active", active},
		{"derived_base", base},
	} {
		if strings.Contains(tc.sql, "repository.scope_id IN (SELECT scope_id FROM backend_generations)") {
			t.Errorf("%s query still contains unconstrained scope_id IN subquery in repo_local_paths", tc.name)
		}
		outerIdx := strings.Index(tc.sql, "FROM backend_with_path AS backend")
		if outerIdx < 0 {
			t.Fatalf("%s query missing outer arm FROM backend_with_path AS backend", tc.name)
		}
		if strings.Contains(tc.sql[outerIdx:], "repo_local_paths") {
			t.Errorf("%s query still references repo_local_paths in the outer SELECT instead of pre-joining in backend_with_path", tc.name)
		}
	}
}

// describeMetricData renders sum datapoints for failure output.
func describeMetricData(data metricdata.Aggregation) string {
	sum, ok := data.(metricdata.Sum[int64])
	if !ok {
		return "(non-sum aggregation)"
	}
	var lines []string
	for _, point := range sum.DataPoints {
		var attrs []string
		for _, attr := range point.Attributes.ToSlice() {
			attrs = append(attrs, string(attr.Key)+"="+attr.Value.String())
		}
		lines = append(lines, fmt.Sprintf("%s => %v", strings.Join(attrs, ","), point.Value))
	}
	return strings.Join(lines, "\n")
}

// driftOverlayFile is one file fact to seed into a generation.
type driftOverlayFile struct {
	factID       string
	stableKey    string
	relativePath string
	tombstone    bool
	payload      string
}

// seedDriftOverlayLiveFixture seeds the #10006 repro on the production
// schema: config scope repository:repo-drift whose full generation
// (gen-full, commit-full) holds backend.tf plus main.tf with two
// resources, a pending delta (gen-delta) touching only outputs.tf, and
// an aligned state scope. Deltas activate between phases.
func seedDriftOverlayLiveFixture(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	now := time.Now().UTC()
	exec := func(what, statement string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, statement, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	stateScope := "state_snapshot:s3:" + coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://drift-bucket/envs/prod.tfstate")

	exec("seed config scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ('repository:repo-drift', 'repository', 'git', 'repo-drift', 'git', 'repo-drift', $1, $1, 'active', 'gen-full', '{}'::jsonb)`, now)
	exec("seed state scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'state_snapshot', 'terraform-state', $1, 'terraform-state', $1, $2, $2, 'active', 'st-gen-1', '{}'::jsonb)`,
		stateScope, now)

	exec("seed gen-full", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status, payload)
VALUES ('gen-full', 'repository:repo-drift', 'sync', 'commit-full', $1, $1, $1, 'active', '{}'::jsonb)`, now)
	exec("seed st-gen-1", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('st-gen-1', $1, 'sync', $2, $2, 'active', '{}'::jsonb)`, stateScope, now)

	insertFileFact := func(factID, generationID string, file driftOverlayFile) {
		t.Helper()
		exec("seed fact "+factID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, 'repository:repo-drift', $2, 'file', fact_domain_family('file'), $3, 'git', $3, $4, $4, $5, $6::jsonb)`,
			factID, generationID, file.stableKey, now, file.tombstone, file.payload)
	}
	backendEntry := `{"backend_kind":"s3","bucket":"drift-bucket","bucket_is_literal":true,` +
		`"key":"envs/prod.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true}`
	insertFileFact("fact-full-repo", "gen-full", driftOverlayFile{
		stableKey: "repository:repo-drift",
		payload:   `{"repo_id":"repo-drift","local_path":"/repo"}`,
	})
	insertFileFact("fact-full-backend", "gen-full", driftOverlayFile{
		stableKey: "file:repo-drift:backend.tf", relativePath: "backend.tf",
		payload: `{"repo_id":"repo-drift","relative_path":"backend.tf","parsed_file_data":` +
			`{"terraform_backends":[` + backendEntry + `],"terraform_variables":[],"terraform_locals":[]}}`,
	})
	insertFileFact("fact-full-main", "gen-full", driftOverlayFile{
		stableKey: "file:repo-drift:main.tf", relativePath: "main.tf",
		payload: `{"repo_id":"repo-drift","relative_path":"main.tf","parsed_file_data":` +
			`{"terraform_resources":[{"resource_type":"aws_instance","resource_name":"a","path":"main.tf"},` +
			`{"resource_type":"aws_instance","resource_name":"b","path":"main.tf"}]}}`,
	})

	seedDriftOverlayDelta(t, ctx, database, "gen-delta", "commit-delta",
		`{"repo_id":"repo-drift","local_path":"/repo","delta_generation":true,`+
			`"delta_relative_paths":["outputs.tf"],"delta_deleted_relative_paths":[]}`,
		[]driftOverlayFile{{
			factID: "fact-delta-outputs", stableKey: "file:repo-drift:outputs.tf", relativePath: "outputs.tf",
			payload: `{"repo_id":"repo-drift","relative_path":"outputs.tf","parsed_file_data":{"terraform_resources":[],"terraform_modules":[]}}`,
		}})

	exec("seed state snapshot", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('fact-state-snapshot', $1, 'st-gen-1', 'terraform_state_snapshot', fact_domain_family('terraform_state_snapshot'), 'snapshot:st-gen-1',
        'terraform-state', 'snapshot:st-gen-1', $2, $2, '{"lineage":"drift-lineage-1","serial":0}'::jsonb)`, stateScope, now)
	for _, name := range []string{"a", "b"} {
		exec("seed state resource "+name, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, 'st-gen-1', 'terraform_state_resource', fact_domain_family('terraform_state_resource'), $3, 'terraform-state', $3, $4, $4, $5::jsonb)`,
			"fact-state-"+name, stateScope, "state:aws_instance."+name, now,
			`{"address":"aws_instance.`+name+`","type":"aws_instance","attributes":{}}`)
	}
}

// seedDriftOverlayDelta seeds one pending delta generation with its
// repository fact and file facts.
func seedDriftOverlayDelta(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	generationID string,
	commit string,
	repositoryPayload string,
	files []driftOverlayFile,
) {
	t.Helper()
	now := time.Now().UTC()
	exec := func(what, statement string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, statement, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	exec("seed "+generationID, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha,
     delta_baseline_commit_sha, delta_union_base_commit_sha,
     observed_at, ingested_at, status, payload)
VALUES ($1, 'repository:repo-drift', 'sync', true, $2,
        'commit-full', 'commit-full', $3, $3, 'pending', '{}'::jsonb)`,
		generationID, commit, now)
	exec("seed "+generationID+" repository fact", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, 'repository:repo-drift', $2, 'repository', fact_domain_family('repository'), 'repository:repo-drift', 'git', 'repository:repo-drift', $3, $3, $4::jsonb)`,
		"fact-"+generationID+"-repo", generationID, now, repositoryPayload)
	for _, file := range files {
		exec("seed fact "+file.factID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, 'repository:repo-drift', $2, 'file', fact_domain_family('file'), $3, 'git', $3, $4, $4, $5, $6::jsonb)`,
			file.factID, generationID, file.stableKey, now, file.tombstone, file.payload)
	}
}

// activateDriftOverlayGeneration supersedes one generation and activates
// the next the way the ingestion Ack does.
func activateDriftOverlayGeneration(t *testing.T, ctx context.Context, database *sql.DB, scopeID, fromID, toID string) {
	t.Helper()
	exec := func(what, statement string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, statement, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	exec("supersede "+fromID, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = $2`, scopeID, fromID)
	exec("activate "+toID, `UPDATE scope_generations SET status = 'active', activated_at = clock_timestamp() WHERE generation_id = $1`, toID)
	exec("point scope "+scopeID, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, toID)
}

type driftAnchorStubRows struct {
	values []sql.NullString
	index  int
}

func (r *driftAnchorStubRows) Next() bool {
	if r.index >= len(r.values) {
		return false
	}
	r.index++
	return true
}

func (r *driftAnchorStubRows) Scan(dest ...any) error {
	target, ok := dest[0].(*sql.NullString)
	if !ok {
		return fmt.Errorf("unexpected scan target %T", dest[0])
	}
	*target = r.values[r.index-1]
	return nil
}

func (*driftAnchorStubRows) Err() error   { return nil }
func (*driftAnchorStubRows) Close() error { return nil }

type driftAnchorStubDB struct {
	active []sql.NullString
}

func (d driftAnchorStubDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return &driftAnchorStubRows{values: d.active}, nil
}

func (driftAnchorStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected write")
}

func (d driftAnchorStubDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return driftAnchorStubTx{driftAnchorStubDB: d}, nil
}

type driftAnchorStubTx struct{ driftAnchorStubDB }

func (driftAnchorStubTx) Commit() error   { return nil }
func (driftAnchorStubTx) Rollback() error { return nil }

// TestCheckDriftConfigAnchorOnReturnsRetryableMismatchError is the #12942
// regression test: a concurrent generation activation racing a drift overlay
// snapshot must return a retryable, self-classifying
// *drift.DriftConfigGenerationMismatchError so the reducer retries boundedly instead
// of dead-lettering on attempt 1 as projection_bug.
func TestCheckDriftConfigAnchorOnReturnsRetryableMismatchError(t *testing.T) {
	t.Parallel()

	const scopeID = "repository:repo-drift"
	if got := drift.TerraformDriftOverlayGenerationMismatchFailureClass; got != "terraform_drift_overlay_generation_mismatch" {
		t.Fatalf("drift.TerraformDriftOverlayGenerationMismatchFailureClass = %q, want terraform_drift_overlay_generation_mismatch", got)
	}

	cases := []struct {
		name         string
		active       sql.NullString
		anchor       string
		wantActive   string
		wantErrorMsg string
	}{
		{
			name:         "stale anchor after concurrent activation",
			active:       sql.NullString{String: "3fb214d0", Valid: true},
			anchor:       "77f99c34",
			wantActive:   "3fb214d0",
			wantErrorMsg: `terraform drift overlay config generation mismatch: anchor "77f99c34" is not the scope's active generation "3fb214d0"`,
		},
		{
			name:         "null active generation with non-empty anchor",
			active:       sql.NullString{Valid: false},
			anchor:       "77f99c34",
			wantActive:   "",
			wantErrorMsg: `terraform drift overlay config generation mismatch: anchor "77f99c34" is not the scope's active generation ""`,
		},
		{
			name:         "null active generation with empty anchor",
			active:       sql.NullString{Valid: false},
			anchor:       "",
			wantActive:   "",
			wantErrorMsg: `terraform drift overlay config generation mismatch: anchor "" is not the scope's active generation ""`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stub := driftAnchorStubDB{active: []sql.NullString{tc.active}}
			directErr := checkDriftConfigAnchorOn(context.Background(), stub, scopeID, tc.anchor)
			if directErr == nil {
				t.Fatal("checkDriftConfigAnchorOn() error = nil, want mismatch error")
			}

			overlay := TerraformDriftOverlay{Store: NewFactStore(stub)}
			_, loadErr := overlay.LoadDriftConfig(context.Background(), scopeID, tc.anchor)
			if loadErr == nil {
				t.Fatal("LoadDriftConfig() error = nil, want mismatch error")
			}

			awsLoader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{OverlaidConfig: overlay.LoadDriftConfig}
			_, awsErr := awsLoader.LoadConfigBundleForAnchor(context.Background(), tfstatebackend.CommitAnchor{
				ScopeID:  scopeID,
				CommitID: tc.anchor,
			})
			if awsErr == nil {
				t.Fatal("LoadConfigBundleForAnchor() error = nil, want mismatch error")
			}

			errs := map[string]error{
				"checkDriftConfigAnchorOn":  directErr,
				"LoadDriftConfig":           loadErr,
				"LoadConfigBundleForAnchor": awsErr,
			}
			if tc.anchor != "" {
				tfLoader := tfstate.PostgresDriftEvidenceLoader{DB: stub, OverlaidConfig: overlay.LoadDriftConfig}
				_, tfErr := tfLoader.LoadDriftEvidence(context.Background(), "state_snapshot:s3:abc", tfstatebackend.CommitAnchor{
					ScopeID:  scopeID,
					CommitID: tc.anchor,
				})
				if tfErr == nil {
					t.Fatal("LoadDriftEvidence() error = nil, want mismatch error")
				}
				errs["LoadDriftEvidence"] = tfErr
			}

			for label, err := range errs {
				var mismatch *drift.DriftConfigGenerationMismatchError
				if !errors.As(err, &mismatch) {
					t.Fatalf("%s error %T (%v) does not match *drift.DriftConfigGenerationMismatchError", label, err, err)
				}
				if mismatch.ScopeID != scopeID || mismatch.AnchorGeneration != tc.anchor || mismatch.ActiveGeneration != tc.wantActive {
					t.Fatalf("%s mismatch = %+v, want ScopeID=%q AnchorGeneration=%q ActiveGeneration=%q",
						label, mismatch, scopeID, tc.anchor, tc.wantActive)
				}
				if got := err.Error(); got != tc.wantErrorMsg {
					t.Fatalf("%s Error() = %q, want %q", label, got, tc.wantErrorMsg)
				}
				if !mismatch.Retryable() || !reducer.IsRetryable(err) {
					t.Fatalf("%s Retryable=%v reducer.IsRetryable=%v, want true", label, mismatch.Retryable(), reducer.IsRetryable(err))
				}
				if got := mismatch.FailureClass(); got != drift.TerraformDriftOverlayGenerationMismatchFailureClass {
					t.Fatalf("%s FailureClass() = %q, want %q", label, got, drift.TerraformDriftOverlayGenerationMismatchFailureClass)
				}
			}

			wrapped := fmt.Errorf("load cloud inventory evidence: %w", loadErr)
			if slices.Contains(reducerqueue.NonCountingReducerRetryFailureClasses(), drift.TerraformDriftOverlayGenerationMismatchFailureClass) {
				t.Fatalf("%q must NOT be enrolled in nonCountingReducerRetryFailureClasses (retries must stay bounded)",
					drift.TerraformDriftOverlayGenerationMismatchFailureClass)
			}
			q := reducerqueue.ReducerQueue{MaxAttempts: 3}
			retryableAt := func(attempts int) bool {
				return q.Retryable(wrapped, drift.TerraformDriftOverlayGenerationMismatchFailureClass, reducercontract.Intent{AttemptCount: attempts})
			}
			if !retryableAt(1) || !retryableAt(2) {
				t.Fatalf("reducerqueue.ReducerQueue.Retryable() = false on attempts 1..2, want true")
			}
			if retryableAt(3) {
				t.Fatalf("reducerqueue.ReducerQueue.Retryable() = true at attempt 3 (maxAttempts=3), want false (bounded retry)")
			}
			retryClass, _, _ := queuestore.QueueFailureMetadata(wrapped, "reducer_failed")
			if retryClass != drift.TerraformDriftOverlayGenerationMismatchFailureClass {
				t.Fatalf("QueueFailureMetadata() class = %q, want %q", retryClass, drift.TerraformDriftOverlayGenerationMismatchFailureClass)
			}
			dlClass, _, _ := queuestore.DeadLetterTriageMetadata(wrapped, "reduce_intent", reducer.IsRetryable(wrapped))
			if dlClass != drift.TerraformDriftOverlayGenerationMismatchFailureClass {
				t.Fatalf("DeadLetterTriageMetadata() class = %q, want %q", dlClass, drift.TerraformDriftOverlayGenerationMismatchFailureClass)
			}
			if label := queuestore.BoundedFailureClassLabel(dlClass); label != drift.TerraformDriftOverlayGenerationMismatchFailureClass {
				t.Fatalf("BoundedFailureClassLabel(%q) = %q, want %q", dlClass, label, drift.TerraformDriftOverlayGenerationMismatchFailureClass)
			}
		})
	}

	if err := checkDriftConfigAnchorOn(
		context.Background(),
		driftAnchorStubDB{active: []sql.NullString{{String: "3fb214d0", Valid: true}}},
		scopeID,
		"3fb214d0",
	); err != nil {
		t.Fatalf("matching anchor checkDriftConfigAnchorOn() error = %v, want nil", err)
	}
}
