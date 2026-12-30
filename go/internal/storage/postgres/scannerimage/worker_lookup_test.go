// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

func validLookupRequest() LookupTargetRequest {
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	scopeID := vulnconfig.ScannerImageTargetScopeID(vulnconfig.ScannerImageTarget{
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationHosted,
		TenantID:               "tenant-1",
		WorkspaceID:            "ws-1",
		SubjectClass:           "workload",
		AuthorizationDomain:    "prod-acr",
		ManifestDigest:         digest,
	})
	return LookupTargetRequest{
		WorkItemID:                 "wi-1",
		ScanScopeID:                scopeID,
		ScanGenerationID:           "gen-1",
		ScannerCollectorInstanceID: "scanner-1",
		RegistryDomainsJSON:        []byte(`[{"authorization_domain":"prod-acr","registry":"registry.example.invalid"}]`),
		TenantID:                   "tenant-1",
		WorkspaceID:                "ws-1",
		SubjectClass:               "workload",
		PolicyRevisionHash:         "policy-1",
		ClaimID:                    "claim-1",
		FencingToken:               5,
		OwnerID:                    "owner-1",
	}
}

func validLookupRow(req LookupTargetRequest) []any {
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	return []any{
		req.ScanScopeID,
		req.ScanGenerationID,
		"binding-1",
		req.WorkItemID,
		req.ClaimID,
		req.FencingToken,
		req.OwnerID,
		string(vulnconfig.ScannerAuthorizationHosted),
		req.TenantID,
		req.WorkspaceID,
		req.SubjectClass,
		req.PolicyRevisionHash,
		"prod-acr",
		digest,
		int64(101),
		"k8s-1",
		"kubernetes://prod",
		"src-gen-1",
		"registry.example.invalid",
		"team/service",
		digest,
		string(vulnconfig.ScannerRuntimeDigestManifest),
		"registry.example.invalid/team/service@" + digest,
		nil,
		req.ScannerCollectorInstanceID,
		[]byte(`{"authorization_domain":"prod-acr","registry":"registry.example.invalid"}`),
		[]byte(`{"producer_grant_epoch":2}`),
	}
}

func TestLookupAndRecordRequestValidation(t *testing.T) {
	t.Parallel()

	base := validLookupRequest()
	if err := base.Validate(); err != nil {
		t.Fatalf("valid lookup request error = %v", err)
	}
	mutators := map[string]func(*LookupTargetRequest){
		"blank_work_item":   func(r *LookupTargetRequest) { r.WorkItemID = " " },
		"blank_scope":       func(r *LookupTargetRequest) { r.ScanScopeID = "" },
		"blank_generation":  func(r *LookupTargetRequest) { r.ScanGenerationID = "" },
		"blank_scanner":     func(r *LookupTargetRequest) { r.ScannerCollectorInstanceID = "" },
		"blank_claim":       func(r *LookupTargetRequest) { r.ClaimID = "" },
		"zero_fence":        func(r *LookupTargetRequest) { r.FencingToken = 0 },
		"negative_fence":    func(r *LookupTargetRequest) { r.FencingToken = -1 },
		"blank_owner":       func(r *LookupTargetRequest) { r.OwnerID = "" },
		"empty_domains":     func(r *LookupTargetRequest) { r.RegistryDomainsJSON = nil },
		"non_array_domains": func(r *LookupTargetRequest) { r.RegistryDomainsJSON = []byte(`{"a":1}`) },
		"malformed_domains": func(r *LookupTargetRequest) { r.RegistryDomainsJSON = []byte(`[`) },
	}
	for name, mutate := range mutators {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req := validLookupRequest()
			mutate(&req)
			if err := req.Validate(); err == nil {
				t.Fatalf("%s validated, want error", name)
			}
		})
	}

	rec := RecordScanResultRequest{ResultReceiptID: "receipt-1", LookupTargetRequest: base}
	if err := rec.Validate(); err != nil {
		t.Fatalf("valid record request error = %v", err)
	}
	rec.ResultReceiptID = " "
	if err := rec.Validate(); err == nil {
		t.Fatal("blank receipt id validated, want error")
	}

	// Pin %w wrapping of JSON unmarshal errors (mutation errwrap kill).
	badJSON := validLookupRequest()
	badJSON.RegistryDomainsJSON = []byte(`[`)
	var syntaxErr *json.SyntaxError
	if err := badJSON.Validate(); !errors.As(err, &syntaxErr) {
		t.Fatalf("malformed_domains error = %v, want wrapped *json.SyntaxError", err)
	}
	nonArr := validLookupRequest()
	nonArr.RegistryDomainsJSON = []byte(`{"a":1}`)
	var typeErr *json.UnmarshalTypeError
	if err := nonArr.Validate(); !errors.As(err, &typeErr) {
		t.Fatalf("non_array_domains error = %v, want wrapped *json.UnmarshalTypeError", err)
	}
}

func TestLookupAuthorizedTargetSuccessAndFailureMatrix(t *testing.T) {
	t.Parallel()

	req := validLookupRequest()
	q := &fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{validLookupRow(req)}}}}}
	store := NewStore(q, nil)
	res, err := store.LookupAuthorizedTarget(context.Background(), req)
	if err != nil {
		t.Fatalf("LookupAuthorizedTarget() error = %v", err)
	}
	if res.BindingID != "binding-1" || res.Target.WorkItemID != req.WorkItemID ||
		res.Target.ScanTargetID != req.ScanScopeID || len(res.Target.Sources) != 1 ||
		res.Target.Sources[0].SourceObservationID != 101 || len(res.AuthorityVector) == 0 {
		t.Fatalf("unexpected lookup result = %+v", res)
	}
	if len(q.queries) != 1 || !strings.Contains(q.queries[0], "authorize_scanner_attempt_v2") {
		t.Fatalf("unexpected query = %v", q.queries)
	}

	// Nil database and validation failure.
	if _, err := (&Store{}).LookupAuthorizedTarget(context.Background(), req); err == nil {
		t.Fatal("nil db succeeded, want error")
	}
	badReq := req
	badReq.ClaimID = ""
	if _, err := NewStore(&fakeQueryer{}, nil).LookupAuthorizedTarget(context.Background(), badReq); err == nil {
		t.Fatal("invalid request succeeded, want error")
	}

	// SQLSTATE 28000 maps to ErrTargetNotAuthorized on both QueryContext and rows.Err.
	pgDenied := &pgconn.PgError{Code: "28000", Message: "denied"}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{err: pgDenied}}}, nil).LookupAuthorizedTarget(context.Background(), req); !errors.Is(err, ErrTargetNotAuthorized) {
		t.Fatalf("pg 28000 error = %v, want ErrTargetNotAuthorized", err)
	}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{iterErr: pgDenied}}}}, nil).LookupAuthorizedTarget(context.Background(), req); !errors.Is(err, ErrTargetNotAuthorized) {
		t.Fatalf("pg 28000 iter error = %v, want ErrTargetNotAuthorized", err)
	}

	// Non-28000 error stays unwrapped of ErrTargetNotAuthorized.
	pgOther := &pgconn.PgError{Code: "40001", Message: "serialization"}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{err: pgOther}}}, nil).LookupAuthorizedTarget(context.Background(), req); !errors.Is(err, pgOther) || errors.Is(err, ErrTargetNotAuthorized) {
		t.Fatalf("pg 40001 error = %v, want serialization error only", err)
	}

	// Empty rows -> ErrTargetNotAuthorized.
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{}}}}, nil).LookupAuthorizedTarget(context.Background(), req); !errors.Is(err, ErrTargetNotAuthorized) {
		t.Fatalf("empty rows error = %v, want ErrTargetNotAuthorized", err)
	}

	// Scan, iter, and close errors propagate.
	boom := errors.New("boom")
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{validLookupRow(req)}, scanErr: boom}}}}, nil).LookupAuthorizedTarget(context.Background(), req); !errors.Is(err, boom) {
		t.Fatalf("scanErr = %v, want boom", err)
	}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{validLookupRow(req)}, iterErr: boom}}}}, nil).LookupAuthorizedTarget(context.Background(), req); !errors.Is(err, boom) {
		t.Fatalf("iterErr = %v, want boom", err)
	}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{validLookupRow(req)}, closeErr: boom}}}}, nil).LookupAuthorizedTarget(context.Background(), req); !errors.Is(err, boom) {
		t.Fatalf("closeErr = %v, want boom", err)
	}

	// Every identity / witness mismatch check fails closed with ErrTargetNotAuthorized.
	mismatches := []struct {
		name string
		idx  int
		val  any
	}{
		{"scope", 0, "image://derived/other"},
		{"generation", 1, "other-gen"},
		{"blank_binding", 2, " "},
		{"work_item", 3, "other-wi"},
		{"claim", 4, "other-claim"},
		{"fence", 5, int64(999)},
		{"owner", 6, "other-owner"},
		{"invalid_target_digest", 13, "not-a-digest"},
		{"scanner_instance", 24, "other-scanner"},
		{"empty_vector", 26, []byte(nil)},
	}
	for _, tc := range mismatches {
		t.Run("mismatch_"+tc.name, func(t *testing.T) {
			t.Parallel()
			row := validLookupRow(req)
			row[tc.idx] = tc.val
			_, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{row}}}}}, nil).LookupAuthorizedTarget(context.Background(), req)
			if !errors.Is(err, ErrTargetNotAuthorized) {
				t.Fatalf("%s error = %v, want ErrTargetNotAuthorized", tc.name, err)
			}
		})
	}
}

func TestRecordScanResultSuccessAndFailureMatrix(t *testing.T) {
	t.Parallel()

	req := RecordScanResultRequest{
		ResultReceiptID:     "scanner-receipt:wi-1:claim-1:5",
		LookupTargetRequest: validLookupRequest(),
	}
	q := &fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{{req.ResultReceiptID}}}}}}
	got, err := NewStore(q, nil).RecordScanResult(context.Background(), req)
	if err != nil || got != req.ResultReceiptID {
		t.Fatalf("RecordScanResult() = (%q, %v), want (%q, nil)", got, err, req.ResultReceiptID)
	}
	if len(q.queries) != 1 || !strings.Contains(q.queries[0], "record_scanner_scan_result_v1") {
		t.Fatalf("unexpected query = %v", q.queries)
	}

	if _, err := (&Store{}).RecordScanResult(context.Background(), req); err == nil {
		t.Fatal("nil db succeeded, want error")
	}
	badReq := req
	badReq.ResultReceiptID = ""
	if _, err := NewStore(&fakeQueryer{}, nil).RecordScanResult(context.Background(), badReq); err == nil {
		t.Fatal("invalid request succeeded, want error")
	}

	pgDenied := &pgconn.PgError{Code: "28000", Message: "denied"}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{err: pgDenied}}}, nil).RecordScanResult(context.Background(), req); !errors.Is(err, ErrTargetNotAuthorized) {
		t.Fatalf("pg 28000 error = %v, want ErrTargetNotAuthorized", err)
	}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{iterErr: pgDenied}}}}, nil).RecordScanResult(context.Background(), req); !errors.Is(err, ErrTargetNotAuthorized) {
		t.Fatalf("pg 28000 iter error = %v, want ErrTargetNotAuthorized", err)
	}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{}}}}, nil).RecordScanResult(context.Background(), req); !errors.Is(err, ErrTargetNotAuthorized) {
		t.Fatalf("empty rows error = %v, want ErrTargetNotAuthorized", err)
	}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{{"wrong-receipt"}}}}}}, nil).RecordScanResult(context.Background(), req); !errors.Is(err, ErrTargetNotAuthorized) {
		t.Fatalf("mismatched receipt error = %v, want ErrTargetNotAuthorized", err)
	}

	boom := errors.New("boom")
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{{req.ResultReceiptID}}, scanErr: boom}}}}, nil).RecordScanResult(context.Background(), req); !errors.Is(err, boom) {
		t.Fatalf("scanErr = %v, want boom", err)
	}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{{req.ResultReceiptID}}, iterErr: boom}}}}, nil).RecordScanResult(context.Background(), req); !errors.Is(err, boom) {
		t.Fatalf("iterErr = %v, want boom", err)
	}
	if _, err := NewStore(&fakeQueryer{resps: []queryResp{{rows: &fakeRows{data: [][]any{{req.ResultReceiptID}}, closeErr: boom}}}}, nil).RecordScanResult(context.Background(), req); !errors.Is(err, boom) {
		t.Fatalf("closeErr = %v, want boom", err)
	}
}

type fakePrepareTx struct {
	*fakeQueryer
	execErrOnAttempt error
	attemptArgs      []any
	committed        bool
}

func (tx *fakePrepareTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "INSERT INTO scanner_image_target_attempts") {
		tx.attemptArgs = append([]any(nil), args...)
		if tx.execErrOnAttempt != nil {
			return nil, tx.execErrOnAttempt
		}
	}
	return nil, nil
}

func (tx *fakePrepareTx) Commit() error {
	tx.committed = true
	return nil
}

func (tx *fakePrepareTx) Rollback() error { return nil }

type fakeBeginner struct {
	tx db.Transaction
}

func (b fakeBeginner) Begin(context.Context) (db.Transaction, error) { return b.tx, nil }

func TestPreparePagePersistsScanGenerationIDAndPropagatesInsertError(t *testing.T) {
	t.Parallel()

	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	target := vulnconfig.ScannerImageTarget{
		WorkItemID:             "wi-prep-1",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal,
		AuthorizationDomain:    "prod-acr",
		ManifestDigest:         digest,
		Sources: []vulnconfig.ScannerImageSourceBinding{{
			SourceObservationID:       101,
			SourceCollectorInstanceID: "k8s-1",
			SourceScopeID:             "kubernetes://prod",
			SourceGenerationID:        "src-gen-1",
			Registry:                  "registry.example.invalid",
			Repository:                "team/app",
			RuntimeDigest:             digest,
			RuntimeDigestKind:         vulnconfig.ScannerRuntimeDigestManifest,
			RuntimeImageReference:     "registry.example.invalid/team/app@" + digest,
		}},
	}
	target.ScanTargetID = vulnconfig.ScannerImageTargetScopeID(target)
	now := time.Now().UTC()
	item := workflow.WorkItem{
		WorkItemID:          "wi-prep-1",
		RunID:               "run-prep-1",
		CollectorKind:       scope.CollectorScannerWorker,
		CollectorInstanceID: "scanner-1",
		SourceSystem:        string(scope.CollectorScannerWorker),
		ScopeID:             target.ScanTargetID,
		AcceptanceUnitID:    target.ScanTargetID,
		SourceRunID:         "run-prep-1",
		GenerationID:        "scan-gen-pinned-1",
		FairnessKey:         "scanner_worker:scanner-1:" + target.ScanTargetID,
		Status:              workflow.WorkItemStatusPending,
		VisibleAt:           now,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	run := workflow.Run{
		RunID:       "run-prep-1",
		TriggerKind: workflow.TriggerKindSchedule,
		Status:      workflow.RunStatusCollectionPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	req := validLocalReq()
	auth := InstanceAuthority{
		EnabledProducers:    []string{"kubernetes_live:k8s-1"},
		RegistryDomainsJSON: []byte(`[{"authorization_domain":"prod-acr","registry":"registry.example.invalid"}]`),
	}
	makeProofResps := func() []queryResp {
		return []queryResp{
			{rows: &fakeRows{data: [][]any{{true}}}}, // authorizeDiscovery
			{rows: &fakeRows{data: [][]any{{ // proveSourceV2
				"k8s-1", "kubernetes://prod", "src-gen-1", "registry.example.invalid", "team/app",
				"registry.example.invalid/team/app@" + digest, digest, string(vulnconfig.ScannerRuntimeDigestManifest),
				"payload-hash", "domain-hash", []byte(`{}`), int64(10), int64(1), int64(2), int64(3),
				int64(0), int64(0), int64(0), int64(4), req.ExpectedRolePolicyRevision,
				req.ExpectedDatabaseIdentity, int64(0),
			}}}},
			{rows: &fakeRows{data: [][]any{{false}}}}, // isTargetBindingClosed
		}
	}

	okTx := &fakePrepareTx{fakeQueryer: &fakeQueryer{resps: makeProofResps()}}
	res, err := NewStore(okTx, fakeBeginner{tx: okTx}).PreparePage(
		context.Background(), run, []workflow.WorkItem{item}, []vulnconfig.ScannerImageTarget{target},
		req, auth, vulnconfig.RunningImageDiscoveryCursor{Version: 1}, vulnconfig.RunningImageDiscoveryCursor{Version: 2}, nil,
	)
	if err != nil || len(res.EligibleItems) != 1 || !okTx.committed {
		t.Fatalf("PreparePage(ok) = (%+v, %v, committed=%v)", res, err, okTx.committed)
	}
	if len(okTx.attemptArgs) != 5 || okTx.attemptArgs[4] != "scan-gen-pinned-1" {
		t.Fatalf("attempt insert args = %v, want 5th arg scan-gen-pinned-1", okTx.attemptArgs)
	}

	insertBoom := errors.New("attempt insert failed")
	failTx := &fakePrepareTx{
		fakeQueryer:      &fakeQueryer{resps: makeProofResps()},
		execErrOnAttempt: insertBoom,
	}
	if _, err := NewStore(failTx, fakeBeginner{tx: failTx}).PreparePage(
		context.Background(), run, []workflow.WorkItem{item}, []vulnconfig.ScannerImageTarget{target},
		req, auth, vulnconfig.RunningImageDiscoveryCursor{Version: 1}, vulnconfig.RunningImageDiscoveryCursor{Version: 2}, nil,
	); !errors.Is(err, insertBoom) {
		t.Fatalf("PreparePage(attempt insert error) = %v, want %v", err, insertBoom)
	}
}
