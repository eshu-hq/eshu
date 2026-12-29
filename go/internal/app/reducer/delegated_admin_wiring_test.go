// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestLoadDelegatedAdminAccounts(t *testing.T) {
	t.Parallel()

	t.Run("nil getenv returns nil without error", func(t *testing.T) {
		t.Parallel()
		got, err := loadDelegatedAdminAccounts(nil)
		if err != nil {
			t.Fatalf("loadDelegatedAdminAccounts(nil) error = %v, want nil", err)
		}
		if got != nil {
			t.Fatalf("loadDelegatedAdminAccounts(nil) = %v, want nil", got)
		}
	})

	for _, tc := range []struct {
		name string
		raw  string
		want map[string]struct{}
	}{
		{"unset returns nil", "", nil},
		{"whitespace-only returns nil", "  \t\n ", nil},
		{"single canonical account", "111111111111", map[string]struct{}{"111111111111": {}}},
		{"leading-zero canonical account", "000000000001", map[string]struct{}{"000000000001": {}}},
		{"all-nines boundary account", "999999999999", map[string]struct{}{"999999999999": {}}},
		{
			"comma-separated with spaces and duplicates",
			" 111111111111 , 222222222222 , 111111111111 , 000000000009 ",
			map[string]struct{}{
				"111111111111": {},
				"222222222222": {},
				"000000000009": {},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := loadDelegatedAdminAccounts(func(key string) string {
				if key == delegatedAdminAccountsEnv {
					return tc.raw
				}
				return ""
			})
			if err != nil {
				t.Fatalf("loadDelegatedAdminAccounts(%q) error = %v, want nil", tc.raw, err)
			}
			if !maps.Equal(got, tc.want) {
				t.Fatalf("loadDelegatedAdminAccounts(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		raw     string
		badPart string
	}{
		{"short 5 digits", "12345", "12345"},
		{"short 11 digits", "12345678901", "12345678901"},
		{"long 13 digits", "1234567890123", "1234567890123"},
		{"all zeros", "000000000000", "000000000000"},
		{"alpha first char", "a11111111111", "a11111111111"},
		{"alpha last char", "11111111111a", "11111111111a"},
		{"slash below zero ascii", "111111/11111", "111111/11111"},
		{"colon above nine ascii", "111111:11111", "111111:11111"},
		{"plus sign", "+11111111111", "+11111111111"},
		{"empty middle segment", "111111111111,,222222222222", ""},
		{"whitespace middle segment", "111111111111,   ,222222222222", "   "},
		{"trailing comma", "111111111111,", ""},
		{"leading comma", ",111111111111", ""},
		{"lone comma", ",", ""},
		{"valid then invalid", "111111111111,not-an-account", "not-an-account"},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := loadDelegatedAdminAccounts(func(key string) string {
				if key == delegatedAdminAccountsEnv {
					return tc.raw
				}
				return ""
			})
			if err == nil {
				t.Fatalf("loadDelegatedAdminAccounts(%q) = %v, want error", tc.raw, got)
			}
			if !strings.Contains(err.Error(), delegatedAdminAccountsEnv) {
				t.Fatalf("error %q does not name %s", err.Error(), delegatedAdminAccountsEnv)
			}
			if tc.badPart != "" && !strings.Contains(err.Error(), tc.badPart) {
				t.Fatalf("error %q does not name offending segment %q", err.Error(), tc.badPart)
			}
		})
	}
}

type delegatedAdminFindingWiringDB struct {
	fakeReducerDB
	scopeID      string
	generationID string
	findingAcct  string
}

func (f *delegatedAdminFindingWiringDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	if strings.Contains(query, "FROM fact_records") {
		payload, err := json.Marshal(map[string]any{
			"provider":       "aws",
			"source_service": "guardduty",
			"account_id":     f.findingAcct,
			"region":         "us-east-1",
			"finding_id":     "gd-delegated-wiring",
			"dedup_key":      "dk-delegated-wiring",
			"finding_type":   "Recon:EC2/Portscan",
			"severity_label": "HIGH",
			"record_state":   "ACTIVE",
		})
		if err != nil {
			return nil, err
		}
		return &crossScopeReadinessRows{rows: [][]any{{
			"fact-delegated-1",
			f.scopeID,
			f.generationID,
			cloud.SecurityFindingFactKind,
			"aws/guardduty/gd-delegated-wiring",
			"",
			"cloud_security_finding",
			int64(1),
			facts.SourceConfidenceReported,
			"aws",
			"aws/guardduty/gd-delegated-wiring",
			"",
			"",
			time.Now().UTC(),
			false,
			payload,
		}}}, nil
	}
	if strings.Contains(query, "FROM incident_finding_keys") {
		return &fakeEmptyRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

type recordingDelegatedGraphExecutor struct {
	mu    sync.Mutex
	stmts []sourcecypher.Statement
}

func (e *recordingDelegatedGraphExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stmts = append(e.stmts, stmt)
	return nil
}

func (e *recordingDelegatedGraphExecutor) wroteFindingMerge() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, stmt := range e.stmts {
		if strings.Contains(stmt.Cypher, "MERGE (f:CloudSecurityFinding") {
			return true
		}
	}
	return false
}

// TestBuildReducerServiceWiresDelegatedAdminAccounts pins the startup seam:
// ESHU_AWS_DELEGATED_ADMIN_ACCOUNTS reaches the cloud security finding handler
// in the registry (admitting foreign findings only for listed admin accounts),
// defaults to deny when unset, and fails startup on invalid values.
func TestBuildReducerServiceWiresDelegatedAdminAccounts(t *testing.T) {
	t.Parallel()

	const (
		adminAcct  = "111111111111"
		memberAcct = "222222222222"
		adminScope = "aws:111111111111:us-east-1:guardduty"
		// fakeReducerDB reports "generation-456" as the active generation.
		genID = "generation-456"
	)

	t.Run("invalid env fails startup", func(t *testing.T) {
		t.Parallel()
		database := &fakeReducerTransactionalDB{}
		_, err := buildReducerService(
			context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
			postgres.NewSharedIntentStore(database), stubCypherReader{}, &recordingEdgeGraphReader{},
			obligationConsumerDisabledGetenv(func(key string) string {
				if key == delegatedAdminAccountsEnv {
					return adminAcct + ",bad"
				}
				return ""
			}),
			nil, nil, nil, nil,
		)
		if err == nil || !strings.Contains(err.Error(), delegatedAdminAccountsEnv) {
			t.Fatalf("buildReducerService() error = %v, want error naming %s", err, delegatedAdminAccountsEnv)
		}
	})

	runIntent := func(t *testing.T, envVal string) (reducercontract.Result, *recordingDelegatedGraphExecutor, error) {
		t.Helper()
		database := &delegatedAdminFindingWiringDB{
			scopeID:      adminScope,
			generationID: genID,
			findingAcct:  memberAcct,
		}
		graphExec := &recordingDelegatedGraphExecutor{}
		service, err := buildReducerService(
			context.Background(), database, graphExec, stubCypherExecutor{},
			postgres.NewSharedIntentStore(database), stubCypherReader{}, &recordingEdgeGraphReader{},
			obligationConsumerDisabledGetenv(func(key string) string {
				if key == delegatedAdminAccountsEnv {
					return envVal
				}
				return ""
			}),
			nil, nil, nil, nil,
		)
		if err != nil {
			t.Fatalf("buildReducerService(%q) error = %v, want nil", envVal, err)
		}
		now := time.Now().UTC()
		res, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
			IntentID:        "delegated-admin-wiring",
			Domain:          reducer.DomainCloudSecurityFindingMaterialization,
			ScopeID:         adminScope,
			GenerationID:    genID,
			SourceSystem:    "aws",
			Cause:           "facts projected",
			AttemptCount:    2,
			RelatedScopeIDs: []string{adminScope},
			EnqueuedAt:      now,
			AvailableAt:     now,
			Status:          reducer.IntentStatusPending,
		})
		return res, graphExec, execErr
	}

	t.Run("unset allowlist quarantines foreign finding", func(t *testing.T) {
		t.Parallel()
		res, graphExec, err := runIntent(t, "")
		if err != nil {
			t.Fatalf("Execute() error = %v, want nil (quarantined foreign finding skips cloudposture write)", err)
		}
		if got := res.SubSignals["input_invalid_facts"]; got != 1 {
			t.Fatalf("SubSignals[input_invalid_facts] = %v, want 1", got)
		}
		if res.CanonicalWrites != 0 {
			t.Fatalf("CanonicalWrites = %d, want 0", res.CanonicalWrites)
		}
		if graphExec.wroteFindingMerge() {
			t.Fatal("unexpected CloudSecurityFinding MERGE write when ESHU_AWS_DELEGATED_ADMIN_ACCOUNTS is unset")
		}
	})

	t.Run("allowlisted admin account admits foreign finding", func(t *testing.T) {
		t.Parallel()
		_, graphExec, err := runIntent(t, adminAcct)
		if err != nil && !strings.Contains(err.Error(), "cloudposture store requires a transactional database") {
			t.Fatalf("Execute() error = %v, want nil or non-tx cloudposture stub error", err)
		}
		if !graphExec.wroteFindingMerge() {
			t.Fatal("expected CloudSecurityFinding MERGE write for allowlisted delegated-admin account")
		}
	})
}
