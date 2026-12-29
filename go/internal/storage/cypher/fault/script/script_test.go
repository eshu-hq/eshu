// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package script

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// validScriptJSON is a fault script covering every supported fault kind with
// at least one valid trigger variant (and target, where required): the two
// trigger variants of expire-lease-mid-handler (ordinal vs ID) and of
// fail-graph-write-once-then-succeed (statement-ordinal vs operation-match)
// each get their own FaultOp.
const validScriptJSON = `{
  "version": 1,
  "faults": [
    {"kind": "kill-worker-after-claim", "trigger": {"after_claims": 3}},
    {"kind": "expire-lease-mid-handler", "trigger": {"intent_ordinal": 2}},
    {"kind": "expire-lease-mid-handler", "trigger": {"intent_id": "dir:/repo/src"}},
    {"kind": "fail-graph-write-once-then-succeed", "trigger": {"statement_ordinal": 1}, "target": {"lane": "executor-retry"}},
    {"kind": "fail-graph-write-once-then-succeed", "trigger": {"operation_match": "MERGE (n:Directory)"}, "target": {"lane": "queue-retry"}},
    {"kind": "restart-backend-between-phase-groups", "trigger": {"after_phase_groups": 1}},
    {"kind": "fail-terminal", "trigger": {"intent_id": "dir:/repo/vendor"}},
    {"kind": "hold-statement-before-delegation", "trigger": {"operation_match": "MERGE (v)-[rel:SECRETS_IAM_USES_VAULT_POLICY]->(p)"}}
  ]
}`

func TestParse_ValidScriptAllKinds(t *testing.T) {
	t.Parallel()
	s, err := Parse([]byte(validScriptJSON))
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil", err)
	}
	if s.Version != CurrentVersion {
		t.Errorf("Version = %d, want %d", s.Version, CurrentVersion)
	}
	if len(s.Faults) != 8 {
		t.Fatalf("len(Faults) = %d, want 8", len(s.Faults))
	}
	if err := s.Validate(); err != nil {
		t.Errorf("round-tripped script.Validate() = %v, want nil", err)
	}
}

func TestParse_Determinism(t *testing.T) {
	t.Parallel()
	a, err := Parse([]byte(validScriptJSON))
	if err != nil {
		t.Fatalf("Parse() #1 error = %v", err)
	}
	b, err := Parse([]byte(validScriptJSON))
	if err != nil {
		t.Fatalf("Parse() #2 error = %v", err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("Parse() is not deterministic: got %+v and %+v", a, b)
	}
}

func TestParse_Rejects(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		json    string
		wantErr string
	}{
		"version 0 (omitted)": {
			json:    `{"faults":[{"kind":"kill-worker-after-claim","trigger":{"after_claims":1}}]}`,
			wantErr: "version",
		},
		"version 2": {
			json:    `{"version":2,"faults":[{"kind":"kill-worker-after-claim","trigger":{"after_claims":1}}]}`,
			wantErr: "version",
		},
		"unknown kind": {
			json:    `{"version":1,"faults":[{"kind":"detonate-the-cluster","trigger":{"after_claims":1}}]}`,
			wantErr: "unknown fault kind",
		},
		"unknown lane": {
			json:    `{"version":1,"faults":[{"kind":"fail-graph-write-once-then-succeed","trigger":{"statement_ordinal":1},"target":{"lane":"sidecar-retry"}}]}`,
			wantErr: "lane",
		},
		"fail-graph-write-once missing lane": {
			json:    `{"version":1,"faults":[{"kind":"fail-graph-write-once-then-succeed","trigger":{"statement_ordinal":1}}]}`,
			wantErr: "lane",
		},
		"expire-lease trigger with both intent_ordinal and intent_id": {
			json:    `{"version":1,"faults":[{"kind":"expire-lease-mid-handler","trigger":{"intent_ordinal":1,"intent_id":"dir:/x"}}]}`,
			wantErr: "exactly one",
		},
		"expire-lease trigger with neither intent_ordinal nor intent_id": {
			json:    `{"version":1,"faults":[{"kind":"expire-lease-mid-handler","trigger":{}}]}`,
			wantErr: "exactly one",
		},
		"expire-lease trigger with blank intent_id": {
			json:    `{"version":1,"faults":[{"kind":"expire-lease-mid-handler","trigger":{"intent_id":"  "}}]}`,
			wantErr: "intent_id",
		},
		"fail-graph-write-once trigger with both statement_ordinal and operation_match": {
			json:    `{"version":1,"faults":[{"kind":"fail-graph-write-once-then-succeed","trigger":{"statement_ordinal":1,"operation_match":"MERGE"},"target":{"lane":"executor-retry"}}]}`,
			wantErr: "exactly one",
		},
		"fail-graph-write-once trigger with neither statement_ordinal nor operation_match": {
			json:    `{"version":1,"faults":[{"kind":"fail-graph-write-once-then-succeed","trigger":{},"target":{"lane":"executor-retry"}}]}`,
			wantErr: "exactly one",
		},
		"fail-graph-write-once trigger with blank operation_match": {
			json:    `{"version":1,"faults":[{"kind":"fail-graph-write-once-then-succeed","trigger":{"operation_match":" "},"target":{"lane":"executor-retry"}}]}`,
			wantErr: "operation_match",
		},
		"missing after_claims": {
			json:    `{"version":1,"faults":[{"kind":"kill-worker-after-claim","trigger":{}}]}`,
			wantErr: "after_claims",
		},
		"non-positive after_claims (zero)": {
			json:    `{"version":1,"faults":[{"kind":"kill-worker-after-claim","trigger":{"after_claims":0}}]}`,
			wantErr: "after_claims",
		},
		"non-positive after_claims (negative)": {
			json:    `{"version":1,"faults":[{"kind":"kill-worker-after-claim","trigger":{"after_claims":-1}}]}`,
			wantErr: "after_claims",
		},
		"missing after_phase_groups": {
			json:    `{"version":1,"faults":[{"kind":"restart-backend-between-phase-groups","trigger":{}}]}`,
			wantErr: "after_phase_groups",
		},
		"non-positive after_phase_groups": {
			json:    `{"version":1,"faults":[{"kind":"restart-backend-between-phase-groups","trigger":{"after_phase_groups":0}}]}`,
			wantErr: "after_phase_groups",
		},
		"non-positive intent_ordinal": {
			json:    `{"version":1,"faults":[{"kind":"expire-lease-mid-handler","trigger":{"intent_ordinal":0}}]}`,
			wantErr: "intent_ordinal",
		},
		"non-positive statement_ordinal": {
			json:    `{"version":1,"faults":[{"kind":"fail-graph-write-once-then-succeed","trigger":{"statement_ordinal":0},"target":{"lane":"executor-retry"}}]}`,
			wantErr: "statement_ordinal",
		},
		"fail-terminal missing intent_id": {
			json:    `{"version":1,"faults":[{"kind":"fail-terminal","trigger":{}}]}`,
			wantErr: "intent_id",
		},
		"fail-terminal blank intent_id": {
			json:    `{"version":1,"faults":[{"kind":"fail-terminal","trigger":{"intent_id":"  "}}]}`,
			wantErr: "intent_id",
		},
		"hold missing operation_match": {
			json:    `{"version":1,"faults":[{"kind":"hold-statement-before-delegation","trigger":{}}]}`,
			wantErr: "operation_match",
		},
		"hold blank operation_match": {
			json:    `{"version":1,"faults":[{"kind":"hold-statement-before-delegation","trigger":{"operation_match":"  "}}]}`,
			wantErr: "operation_match",
		},
		"hold rejects target lane": {
			json:    `{"version":1,"faults":[{"kind":"hold-statement-before-delegation","trigger":{"operation_match":"MERGE"},"target":{"lane":"queue-retry"}}]}`,
			wantErr: "lane",
		},
		"non-ordinal duration field on an otherwise-valid trigger": {
			json:    `{"version":1,"faults":[{"kind":"kill-worker-after-claim","trigger":{"after_claims":1,"after_duration":"5s"}}]}`,
			wantErr: "non-ordinal",
		},
		"non-ordinal timestamp field on an otherwise-valid trigger": {
			json:    `{"version":1,"faults":[{"kind":"expire-lease-mid-handler","trigger":{"intent_ordinal":1,"at_timestamp":"2026-07-10T00:00:00Z"}}]}`,
			wantErr: "non-ordinal",
		},
		"non-ordinal random_seed field on an otherwise-valid trigger": {
			json:    `{"version":1,"faults":[{"kind":"restart-backend-between-phase-groups","trigger":{"after_phase_groups":1,"random_seed":42}}]}`,
			wantErr: "non-ordinal",
		},
		"unknown top-level JSON field": {
			json:    `{"version":1,"faults":[{"kind":"kill-worker-after-claim","trigger":{"after_claims":1}}],"schedule":"nightly"}`,
			wantErr: "unknown field",
		},
		"trailing JSON after a valid script": {
			json:    `{"version":1,"faults":[{"kind":"kill-worker-after-claim","trigger":{"after_claims":1}}]} {"trailing":true}`,
			wantErr: "trailing content",
		},
		"trailing junk after a valid script": {
			json:    `{"version":1,"faults":[]}garbage`,
			wantErr: "trailing content",
		},
		"kill-worker-after-claim with cross-kind statement_ordinal": {
			json:    `{"version":1,"faults":[{"kind":"kill-worker-after-claim","trigger":{"after_claims":1,"statement_ordinal":2}}]}`,
			wantErr: "does not accept trigger field",
		},
		"expire-lease-mid-handler with cross-kind after_claims": {
			json:    `{"version":1,"faults":[{"kind":"expire-lease-mid-handler","trigger":{"intent_id":"dir:/x","after_claims":1}}]}`,
			wantErr: "does not accept trigger field",
		},
		"fail-graph-write-once-then-succeed with cross-kind intent_id": {
			json:    `{"version":1,"faults":[{"kind":"fail-graph-write-once-then-succeed","trigger":{"statement_ordinal":1,"intent_id":"dir:/x"},"target":{"lane":"executor-retry"}}]}`,
			wantErr: "does not accept trigger field",
		},
		"restart-backend-between-phase-groups with cross-kind after_claims": {
			json:    `{"version":1,"faults":[{"kind":"restart-backend-between-phase-groups","trigger":{"after_phase_groups":1,"after_claims":1}}]}`,
			wantErr: "does not accept trigger field",
		},
		"fail-terminal with cross-kind intent_ordinal": {
			json:    `{"version":1,"faults":[{"kind":"fail-terminal","trigger":{"intent_id":"dir:/x","intent_ordinal":1}}]}`,
			wantErr: "does not accept trigger field",
		},
		"hold-statement-before-delegation with cross-kind after_claims": {
			json:    `{"version":1,"faults":[{"kind":"hold-statement-before-delegation","trigger":{"operation_match":"MERGE","after_claims":1}}]}`,
			wantErr: "does not accept trigger field",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse([]byte(tc.json))
			if err == nil {
				t.Fatalf("Parse() error = nil, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Parse() error = %q, want it to contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestScript_Validate_DirectConstruction(t *testing.T) {
	t.Parallel()
	after := 1
	duration := "5s"
	s := Script{
		Version: CurrentVersion,
		Faults: []FaultOp{
			{
				Kind: KindKillWorkerAfterClaim,
				Trigger: Trigger{
					AfterClaims:   &after,
					AfterDuration: &duration,
				},
			},
		},
	}
	err := s.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want error rejecting the non-ordinal after_duration field")
	}
	if !strings.Contains(err.Error(), "non-ordinal") {
		t.Errorf("Validate() error = %q, want it to mention the non-ordinal trigger class", err.Error())
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "fault-script.json")
	if err := os.WriteFile(path, []byte(validScriptJSON), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if len(s.Faults) != 8 {
		t.Errorf("len(Faults) = %d, want 8", len(s.Faults))
	}

	if _, err := Load(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("Load() on a missing file error = nil, want error")
	}

	badPath := filepath.Join(dir, "bad-version.json")
	if err := os.WriteFile(badPath, []byte(`{"version":9,"faults":[]}`), 0o600); err != nil {
		t.Fatalf("write bad-version fixture: %v", err)
	}
	if _, err := Load(badPath); err == nil {
		t.Error("Load() on an invalid script error = nil, want error")
	}
}

func TestScript_Validate_EmptyFaultsIsValid(t *testing.T) {
	t.Parallel()
	s := Script{Version: CurrentVersion}
	if err := s.Validate(); err != nil {
		t.Errorf("Validate() on an empty-faults script = %v, want nil", err)
	}
}
