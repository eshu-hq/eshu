// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

type fakeRows struct {
	data     [][]any
	idx      int
	scanErr  error
	iterErr  error
	closeErr error
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan dest=%d row=%d", len(dest), len(row))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *bool:
			*d = row[i].(bool)
		case *int:
			*d = row[i].(int)
		case *int64:
			*d = row[i].(int64)
		case *string:
			*d = row[i].(string)
		case *sql.NullString:
			if row[i] == nil {
				*d = sql.NullString{}
			} else {
				*d = sql.NullString{String: row[i].(string), Valid: true}
			}
		case *[]byte:
			*d = row[i].([]byte)
		default:
			return fmt.Errorf("unsupported scan dest %T", d)
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return r.iterErr }
func (r *fakeRows) Close() error { return r.closeErr }

type queryResp struct {
	rows *fakeRows
	err  error
}

type fakeQueryer struct {
	resps   []queryResp
	queries []string
	args    [][]any
}

func (q *fakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	idx := len(q.queries)
	q.queries = append(q.queries, query)
	q.args = append(q.args, append([]any(nil), args...))
	if idx >= len(q.resps) {
		return nil, fmt.Errorf("unexpected query #%d: %s", idx, query)
	}
	return q.resps[idx].rows, q.resps[idx].err
}

func validLocalReq() vulnconfig.RunningImageDiscoveryRequest {
	return vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: "scanner-1",
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationLocal,
		DiscoveryPolicyRevision:    1,
		LocalSourceScopeIDs:        []string{"kubernetes://prod"},
		Limit:                      1,
		ExpectedRolePolicyRevision: 2,
		ExpectedDatabaseIdentity:   "00000000-0000-0000-0000-000000000002",
	}
}

func validHostedReq() vulnconfig.RunningImageDiscoveryRequest {
	return vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: "scanner-1",
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationHosted,
		TenantID:                   "tenant-1",
		WorkspaceID:                "ws-1",
		SubjectClass:               "workload",
		PolicyRevisionHash:         "hash-1",
		DiscoveryPolicyRevision:    1,
		Limit:                      256,
		ExpectedRolePolicyRevision: 2,
		ExpectedDatabaseIdentity:   "00000000-0000-0000-0000-000000000002",
	}
}

func TestValidateDiscoveryRequestAndBoundaryEdges(t *testing.T) {
	t.Parallel()
	if err := validateDiscoveryRequest(validLocalReq()); err != nil {
		t.Fatalf("valid local request failed: %v", err)
	}
	if err := validateDiscoveryRequest(validHostedReq()); err != nil {
		t.Fatalf("valid hosted request failed: %v", err)
	}

	// Exact boundary for 1024 local scopes succeeds, 1025 fails.
	maxScopes := validLocalReq()
	maxScopes.LocalSourceScopeIDs = make([]string, 1024)
	if err := validateDiscoveryRequest(maxScopes); err != nil {
		t.Fatalf("1024 local scopes failed: %v", err)
	}
	tooMany := validLocalReq()
	tooMany.LocalSourceScopeIDs = make([]string, 1025)
	if err := validateDiscoveryRequest(tooMany); err == nil {
		t.Fatal("1025 local scopes succeeded, want error")
	}

	mutateCases := []struct {
		name string
		fn   func(*vulnconfig.RunningImageDiscoveryRequest)
		base func() vulnconfig.RunningImageDiscoveryRequest
	}{
		{"limit 0", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.Limit = 0 }, validLocalReq},
		{"limit 257", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.Limit = 257 }, validLocalReq},
		{"blank scanner", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.ScannerCollectorInstanceID = "" }, validLocalReq},
		{"rev 0", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.DiscoveryPolicyRevision = 0 }, validLocalReq},
		{"role rev 0", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.ExpectedRolePolicyRevision = 0 }, validLocalReq},
		{"blank db id", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.ExpectedDatabaseIdentity = "" }, validLocalReq},
		{"bad namespace", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.AuthorizationNamespace = "other" }, validLocalReq},
		{"local tenant", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.TenantID = "t" }, validLocalReq},
		{"local workspace", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.WorkspaceID = "w" }, validLocalReq},
		{"local subject", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.SubjectClass = "s" }, validLocalReq},
		{"local policy hash", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.PolicyRevisionHash = "h" }, validLocalReq},
		{"local empty scopes", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.LocalSourceScopeIDs = nil }, validLocalReq},
		{"hosted blank tenant", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.TenantID = "" }, validHostedReq},
		{"hosted blank workspace", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.WorkspaceID = "" }, validHostedReq},
		{"hosted blank subject", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.SubjectClass = "" }, validHostedReq},
		{"hosted blank policy", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.PolicyRevisionHash = "" }, validHostedReq},
		{"hosted local scopes", func(r *vulnconfig.RunningImageDiscoveryRequest) { r.LocalSourceScopeIDs = []string{"s"} }, validHostedReq},
	}
	for _, tc := range mutateCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := tc.base()
			tc.fn(&req)
			if err := validateDiscoveryRequest(req); err == nil {
				t.Fatalf("validateDiscoveryRequest(%s) = nil, want error", tc.name)
			}
		})
	}
}

func candidateRow(obsID int64, domain string) []any {
	digest := "sha256:" + strings.Repeat("a", 64)
	return []any{
		obsID, "k8s-1", "kubernetes://prod", "gen-1",
		"pod-1", "c-1", "kubernetes_pod", "running_container",
		"rev-1", "registry.example.invalid", "apps/api",
		"registry.example.invalid/apps/api@" + digest, digest, "manifest",
		digest, "", domain,
	}
}

func TestListAuthorizedRunningImageObservationsPageNonExhaustedAndExhausted(t *testing.T) {
	t.Parallel()
	auth := InstanceAuthority{
		EnabledProducers:    []string{"kubernetes_live:k8s-1"},
		RegistryDomainsJSON: []byte(`[{"authorization_domain":"ecr-prod","registry":"registry.example.invalid"}]`),
	}

	// Non-exhausted page: cursor upper==0 triggers readDiscoveryUpper, 2 candidates
	// returned for Limit=1 -> truncates to 1, Exhausted=false, cursor carries upper & last key.
	fq := &fakeQueryer{
		resps: []queryResp{
			{rows: &fakeRows{data: [][]any{{true}}}},
			{rows: &fakeRows{data: [][]any{{int64(4), int64(0), int64(0), ""}}}},
			{rows: &fakeRows{data: [][]any{{int64(99)}}}},
			{rows: &fakeRows{data: [][]any{candidateRow(10, "ecr-a"), candidateRow(11, "ecr-b")}}},
			{rows: &fakeRows{data: [][]any{{"tag_only", 3}, {"unresolved_config", 2}}}},
		},
	}
	store := NewStore(fq, nil)
	page, err := store.ListAuthorizedRunningImageObservationsPage(context.Background(), validLocalReq(), auth)
	if err != nil {
		t.Fatalf("non-exhausted page error = %v", err)
	}
	if page.Exhausted || len(page.Candidates) != 1 || page.Candidates[0].ObservationID != 10 {
		t.Fatalf("unexpected non-exhausted candidates: exhausted=%v len=%d", page.Exhausted, len(page.Candidates))
	}
	if page.ExpectedCursor.Version != 4 || page.NextCursor.Version != 5 ||
		page.NextCursor.CycleUpperObservationID != 99 || page.NextCursor.AfterObservationID != 10 ||
		page.NextCursor.AfterAuthorizationDomain != "ecr-a" {
		t.Fatalf("unexpected non-exhausted next cursor: %+v", page.NextCursor)
	}
	if page.SkippedTagOnly != 3 || page.SkippedUnresolvedConfig != 2 {
		t.Fatalf("skip counts = (%d,%d), want (3,2)", page.SkippedTagOnly, page.SkippedUnresolvedConfig)
	}
	if localArg, ok := fq.args[3][6].([]string); !ok || len(localArg) != 1 || localArg[0] != "kubernetes://prod" {
		t.Fatalf("local scopes arg = %#v, want []string{\"kubernetes://prod\"}", fq.args[3][6])
	}
	if !strings.Contains(fq.queries[3], "LIMIT 2") {
		t.Fatalf("candidates query did not pass Limit+1=2: %s", fq.queries[3])
	}
	if len(fq.args[4]) != 16 || fq.args[4][14] != int64(10) || fq.args[4][15] != "ecr-a" {
		t.Fatalf("non-exhausted skip args = %v, want trailing (10, ecr-a)", fq.args[4])
	}

	// Exhausted hosted page with existing non-zero CycleUpperObservationID skips
	// readDiscoveryUpper and resets NextCursor cycle fields.
	fq2 := &fakeQueryer{
		resps: []queryResp{
			{rows: &fakeRows{data: [][]any{{true}}}},
			{rows: &fakeRows{data: [][]any{{int64(7), int64(50), int64(10), "ecr-a"}}}},
			{rows: &fakeRows{data: [][]any{candidateRow(12, "ecr-b")}}},
			{rows: &fakeRows{data: [][]any{}}},
		},
	}
	req2 := validHostedReq()
	req2.Limit = 1
	page2, err := NewStore(fq2, nil).ListAuthorizedRunningImageObservationsPage(context.Background(), req2, auth)
	if err != nil {
		t.Fatalf("exhausted page error = %v", err)
	}
	if !page2.Exhausted || len(page2.Candidates) != 1 ||
		page2.NextCursor.Version != 8 || page2.NextCursor.CycleUpperObservationID != 0 ||
		page2.NextCursor.AfterObservationID != 0 || page2.NextCursor.AfterAuthorizationDomain != "" {
		t.Fatalf("unexpected exhausted page: %+v", page2)
	}
	if hostedLocalArg, ok := fq2.args[2][6].([]string); !ok || hostedLocalArg == nil || len(hostedLocalArg) != 0 {
		t.Fatalf("hosted local scopes arg = %#v, want non-nil empty []string{}", fq2.args[2][6])
	}
	if len(fq2.queries) != 4 {
		t.Fatalf("expected 4 queries (upper skipped when CycleUpperObservationID>0), got %d", len(fq2.queries))
	}
}

func TestListAuthorizedRunningImageObservationsPageErrors(t *testing.T) {
	t.Parallel()
	auth := InstanceAuthority{RegistryDomainsJSON: []byte(`[]`)}
	boom := errors.New("db failed")

	// Non-nil store with nil database fails closed.
	if _, err := NewStore(nil, nil).ListAuthorizedRunningImageObservationsPage(context.Background(), validLocalReq(), auth); err == nil {
		t.Fatal("nil database succeeded")
	}
	// Invalid request / authority fail before DB calls.
	if _, err := NewStore(&fakeQueryer{}, nil).ListAuthorizedRunningImageObservationsPage(context.Background(), vulnconfig.RunningImageDiscoveryRequest{}, auth); err == nil {
		t.Fatal("invalid request succeeded")
	}
	if _, err := NewStore(&fakeQueryer{}, nil).ListAuthorizedRunningImageObservationsPage(context.Background(), validLocalReq(), InstanceAuthority{}); err == nil {
		t.Fatal("invalid authority succeeded")
	}

	errCases := []struct {
		name  string
		resps []queryResp
	}{
		{"authorize err", []queryResp{{err: boom}}},
		{"authorize absent", []queryResp{{rows: &fakeRows{}}}},
		{"authorize denied", []queryResp{{rows: &fakeRows{data: [][]any{{false}}}}}},
		{"cursor err", []queryResp{{rows: &fakeRows{data: [][]any{{true}}}}, {err: boom}}},
		{"cursor close err", []queryResp{{rows: &fakeRows{data: [][]any{{true}}}}, {rows: &fakeRows{closeErr: boom}}}},
		{"upper err", []queryResp{{rows: &fakeRows{data: [][]any{{true}}}}, {rows: &fakeRows{}}, {err: boom}}},
		{"upper absent", []queryResp{{rows: &fakeRows{data: [][]any{{true}}}}, {rows: &fakeRows{}}, {rows: &fakeRows{}}}},
		{"candidates err", []queryResp{{rows: &fakeRows{data: [][]any{{true}}}}, {rows: &fakeRows{data: [][]any{{int64(1), int64(5), int64(0), ""}}}}, {err: boom}}},
		{"skip err", []queryResp{{rows: &fakeRows{data: [][]any{{true}}}}, {rows: &fakeRows{data: [][]any{{int64(1), int64(5), int64(0), ""}}}}, {rows: &fakeRows{}}, {err: boom}}},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewStore(&fakeQueryer{resps: tc.resps}, nil).ListAuthorizedRunningImageObservationsPage(context.Background(), validLocalReq(), auth); err == nil {
				t.Fatalf("%s succeeded, want error", tc.name)
			}
		})
	}
}
