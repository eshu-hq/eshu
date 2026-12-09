// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type fakeCVEGraph struct {
	mu      sync.Mutex
	calls   []recordedGraphCall
	handler func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (f *fakeCVEGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.mu.Lock()
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	f.calls = append(f.calls, recordedGraphCall{cypher: cypher, params: cp})
	f.mu.Unlock()
	if f.handler != nil {
		return f.handler(cypher, cp)
	}
	return nil, nil
}

func (f *fakeCVEGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := f.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

type fakeAdvisoryStore struct {
	rows []advisory.EvidenceRow
	err  error
}

func (f *fakeAdvisoryStore) ListAdvisoryEvidence(_ context.Context, _ advisory.EvidenceFilter) ([]advisory.EvidenceRow, error) {
	return f.rows, f.err
}

type fakeImpactStore struct {
	rows       []impact.FindingRow
	err        error
	lastFilter impact.FindingFilter
}

func (f *fakeImpactStore) ListSupplyChainImpactFindings(_ context.Context, filter impact.FindingFilter) ([]impact.FindingRow, error) {
	f.lastFilter = filter
	return f.rows, f.err
}

type fakeAlertStore struct {
	rows       []supplychain.SecurityAlertReconciliationRow
	err        error
	lastFilter supplychain.SecurityAlertReconciliationFilter
}

func (f *fakeAlertStore) ListSecurityAlertReconciliations(_ context.Context, filter supplychain.SecurityAlertReconciliationFilter) ([]supplychain.SecurityAlertReconciliationRow, error) {
	f.lastFilter = filter
	return f.rows, f.err
}

type fakeContainerStore struct {
	rows []supplychain.ContainerImageIdentityRow
	err  error
}

func (f *fakeContainerStore) ListContainerImageIdentities(_ context.Context, _ supplychain.ContainerImageIdentityFilter) ([]supplychain.ContainerImageIdentityRow, error) {
	return f.rows, f.err
}

type fakeSBOMStore struct {
	page supplychain.SBOMAttestationAttachmentPage
	err  error
}

func (f *fakeSBOMStore) ListSBOMAttestationAttachments(_ context.Context, _ supplychain.SBOMAttestationAttachmentFilter) (supplychain.SBOMAttestationAttachmentPage, error) {
	return f.page, f.err
}

type fakeRepoNameContentStore struct {
	querycontract.ContentStore
	entries []querycontract.RepositoryCatalogEntry
}

func (f *fakeRepoNameContentStore) MatchRepositoriesByIDs(_ context.Context, _ []string) ([]querycontract.RepositoryCatalogEntry, error) {
	return f.entries, nil
}

func TestCVECorrelationValidationAndEmptyGrant(t *testing.T) {
	t.Parallel()

	fg := &fakeCVEGraph{}
	h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	for _, bad := range []string{
		"/api/v0/security/cve/not-a-cve/correlation",
		"/api/v0/security/cve/CVE-2024-123/correlation",
		"/api/v0/security/cve/GHSA-xxxx-yyyy-zzzz/correlation",
	} {
		req := httptest.NewRequest(http.MethodGet, bad, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s status = %d, want 400; body=%s", bad, rec.Code, rec.Body.String())
		}
	}

	emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeScoped,
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cve/cve-2024-3094/correlation", nil).WithContext(emptyCtx)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty grant status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(fg.calls) != 0 {
		t.Fatalf("empty grant made %d graph calls, want 0", len(fg.calls))
	}
	var env struct {
		Data  CVECorrelationResponse      `json:"data"`
		Truth querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Data.CVEID != "CVE-2024-3094" {
		t.Fatalf("cve_id = %q, want normalized CVE-2024-3094", env.Data.CVEID)
	}
	if env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
		t.Fatalf("truth.basis = %q, want %q", env.Truth.Basis, querycontract.TruthBasisNoBackendRead)
	}
}

func TestCVECorrelationCodeOnlyCloudOnlyAndOverlapping(t *testing.T) {
	t.Parallel()

	t.Run("code_only_with_repo_hydration_and_missing_cloud_bridge", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Neo4j: &fakeCVEGraph{},
			Content: &fakeRepoNameContentStore{
				entries: []querycontract.RepositoryCatalogEntry{
					{ID: "repo-1", Name: "payments-api", RepoSlug: "acme/payments-api"},
				},
			},
			AdvisoryEvidence: &fakeAdvisoryStore{
				rows: []advisory.EvidenceRow{
					{
						CanonicalID: "CVE-2024-3094",
						CVEIDs:      []string{"CVE-2024-3094"},
						GHSAIDs:     []string{"GHSA-1111-2222-3333"},
						Sources:     []advisory.SourceEvidence{{Source: "nvd", SeverityLabel: "CRITICAL", CVSSScore: 10.0}},
						EPSS:        []advisory.EPSSObservation{{Source: "first", Probability: "0.91", Percentile: "0.99", ScoreDate: "2026-12-01"}},
						KEV:         []advisory.KEVObservation{{DateAdded: "2024-03-29"}},
					},
				},
			},
			ImpactFindings: &fakeImpactStore{
				rows: []impact.FindingRow{
					{
						FindingID:       "finding-1",
						CVEID:           "CVE-2024-3094",
						RepositoryID:    "repo-1",
						PackageID:       "pkg:npm/xz-utils",
						PackageName:     "xz-utils",
						Ecosystem:       "npm",
						ObservedVersion: "5.6.0",
						FixedVersion:    "5.6.2",
						Status:          "affected_exact",
						PriorityBucket:  "critical",
						KnownExploited:  true,
					},
				},
			},
			SecurityAlerts: &fakeAlertStore{
				rows: []supplychain.SecurityAlertReconciliationRow{
					{
						ReconciliationID:     "rec-1",
						ReconciliationStatus: "matched",
						ProviderAlert: supplychain.ProviderSecurityAlertRow{
							Provider:        "github_dependabot",
							ProviderAlertID: "42",
							ProviderState:   "open",
							RepositoryID:    "repo-1",
							PackageName:     "xz-utils",
							Severity:        "critical",
						},
					},
				},
			},
			ContainerImageIdentities: &fakeContainerStore{},
			SBOMAttachments:          &fakeSBOMStore{},
			Profile:                  querycontract.ProfileLocalAuthoritative,
		}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cve/CVE-2024-3094/correlation", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data CVECorrelationResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Vulnerability == nil || !env.Data.Vulnerability.KnownExploited || env.Data.Vulnerability.CVSSScore != 10.0 {
			t.Fatalf("vulnerability = %+v", env.Data.Vulnerability)
		}
		if len(env.Data.CodeImpact) != 1 || env.Data.CodeImpact[0].RepositoryName != "acme/payments-api" {
			t.Fatalf("code_impact = %+v", env.Data.CodeImpact)
		}
		if env.Data.Summary.CodeReposCount != 1 || env.Data.Summary.AlertsCount != 1 || env.Data.Summary.CloudFindingsCount != 0 || env.Data.Summary.CorrelatesCodeAndCloud {
			t.Fatalf("summary = %+v", env.Data.Summary)
		}
		if !hasBridgeCode(env.Data.MissingBridges, "no_cloud_findings") || !hasBridgeCode(env.Data.MissingBridges, "no_oci_source_label") {
			t.Fatalf("missing_bridges = %+v", env.Data.MissingBridges)
		}
	})

	t.Run("cloud_only_inspector2_package_vulnerability_and_toxic_host", func(t *testing.T) {
		t.Parallel()
		fg := &fakeCVEGraph{
			handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "f.finding_type IN $finding_types"):
					return []map[string]any{
						{
							"uid":            "csf:1",
							"provider":       "aws",
							"source_service": "inspector2",
							"account_id":     "111122223333",
							"region":         "us-east-1",
							"finding_id":     "arn:aws:inspector2:us-east-1:111122223333:finding/f1",
							"dedup_key":      "dk1",
							"finding_type":   "PACKAGE_VULNERABILITY/CVE-2024-3094",
							"severity_label": "CRITICAL",
							"severity_rank":  int64(5),
							"record_state":   "ACTIVE",
							"title":          "CVE-2024-3094 - xz-utils",
						},
					}, nil
				case strings.Contains(cypher, "MATCH (f:CloudSecurityFinding {uid: target_finding_uid})-[:AFFECTS]->(r:CloudResource)"):
					return []map[string]any{
						{
							"finding_uid":   "csf:1",
							"uid":           "aws:ec2:i-0123456789abcdef0",
							"arn":           "arn:aws:ec2:us-east-1:111122223333:instance/i-0123456789abcdef0",
							"resource_id":   "i-0123456789abcdef0",
							"resource_type": "aws_ec2_instance",
						},
					}, nil
				case strings.Contains(cypher, "ToxicCombinationFinding"):
					return []map[string]any{
						{
							"uid":          "tcf:1",
							"rule_id":      "public_ec2_admin_iam",
							"title":        "Internet-exposed EC2 with broad IAM",
							"severity":     "critical",
							"risk_score":   int64(95),
							"factor_count": int64(3),
							"host_uid":     "aws:ec2:i-0123456789abcdef0",
							"host_arn":     "arn:aws:ec2:us-east-1:111122223333:instance/i-0123456789abcdef0",
							"account_id":   "111122223333",
							"region":       "us-east-1",
						},
					}, nil
				default:
					return nil, nil
				}
			},
		}
		h := &Handler{
			Neo4j:          fg,
			ImpactFindings: &fakeImpactStore{},
			Profile:        querycontract.ProfileLocalAuthoritative,
		}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cve/CVE-2024-3094/correlation", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data CVECorrelationResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Summary.CloudFindingsCount != 1 || env.Data.Summary.ToxicHostsCount != 1 || len(env.Data.Summary.CloudAccounts) != 1 {
			t.Fatalf("summary = %+v", env.Data.Summary)
		}
		if !hasBridgeCode(env.Data.MissingBridges, "no_code_findings") {
			t.Fatalf("expected no_code_findings in missing_bridges: %+v", env.Data.MissingBridges)
		}
		// Verify Inspector2 finding_type anchor param was constructed properly.
		matchedFindingQuery := false
		for _, call := range fg.calls {
			if strings.Contains(call.cypher, "f.finding_type IN $finding_types") {
				matchedFindingQuery = true
				types, _ := call.params["finding_types"].([]string)
				if len(types) != 2 || types[0] != "PACKAGE_VULNERABILITY/CVE-2024-3094" || types[1] != "CVE-2024-3094" {
					t.Fatalf("finding_types = %v", call.params["finding_types"])
				}
			}
		}
		if !matchedFindingQuery {
			t.Fatalf("expected cloud findings query using finding_type IN $finding_types")
		}
	})

	t.Run("overlapping_code_and_cloud_with_and_without_oci_sbom_bridge", func(t *testing.T) {
		t.Parallel()
		digest := "sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
		fg := &fakeCVEGraph{
			handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "f.finding_type IN $finding_types") {
					return []map[string]any{
						{
							"uid":            "csf:ecr1",
							"provider":       "aws",
							"source_service": "inspector2",
							"account_id":     "111122223333",
							"region":         "us-east-1",
							"finding_id":     "f-ecr-1",
							"dedup_key":      "dk-ecr-1",
							"finding_type":   "PACKAGE_VULNERABILITY/CVE-2024-3094",
							"severity_label": "CRITICAL",
							"severity_rank":  int64(5),
							"record_state":   "ACTIVE",
						},
					}, nil
				}
				return nil, nil
			},
		}
		// Case A: WITH verified OCI image + SBOM attachment.
		hWithBridge := &Handler{
			Neo4j: fg,
			ImpactFindings: &fakeImpactStore{
				rows: []impact.FindingRow{
					{
						FindingID:     "finding-img-1",
						CVEID:         "CVE-2024-3094",
						RepositoryID:  "repo-1",
						SubjectDigest: digest,
						PackageName:   "openssl",
						Status:        "affected_exact",
					},
				},
			},
			ContainerImageIdentities: &fakeContainerStore{
				rows: []supplychain.ContainerImageIdentityRow{
					{
						IdentityID:               "img-1",
						Digest:                   digest,
						ImageRef:                 "111122223333.dkr.ecr.us-east-1.amazonaws.com/app@" + digest,
						SourceRepositoryIDs:      []string{"repo-1"},
						SourceRevisionProvenance: "oci_config_source_label",
					},
				},
			},
			SBOMAttachments: &fakeSBOMStore{
				page: supplychain.SBOMAttestationAttachmentPage{
					Attachments: []supplychain.SBOMAttestationAttachmentRow{
						{
							AttachmentID:     "att-1",
							SubjectDigest:    digest,
							DocumentID:       "sbom-doc-1",
							AttachmentStatus: "attached",
							Format:           "spdx",
						},
					},
				},
			},
			Profile: querycontract.ProfileLocalAuthoritative,
		}
		mux := http.NewServeMux()
		hWithBridge.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cve/CVE-2024-3094/correlation", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("with bridge status = %d, want 200", rec.Code)
		}
		var envA struct {
			Data CVECorrelationResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &envA); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !envA.Data.Summary.CorrelatesCodeAndCloud || envA.Data.Summary.ContainerImagesCount != 1 || envA.Data.Summary.SBOMAttachmentsCount != 1 {
			t.Fatalf("summary = %+v", envA.Data.Summary)
		}
		if hasBridgeCode(envA.Data.MissingBridges, "no_oci_source_label") || hasBridgeCode(envA.Data.MissingBridges, "no_sbom_attachment") {
			t.Fatalf("unexpected missing OCI/SBOM bridge when present: %+v", envA.Data.MissingBridges)
		}

		// Case B: Ambiguous / unbridged overlap (both code and cloud match CVE, no OCI/SBOM link).
		hNoBridge := &Handler{
			Neo4j:                    fg,
			ImpactFindings:           hWithBridge.ImpactFindings,
			ContainerImageIdentities: &fakeContainerStore{},
			SBOMAttachments:          &fakeSBOMStore{},
			Profile:                  querycontract.ProfileLocalAuthoritative,
		}
		muxB := http.NewServeMux()
		hNoBridge.Mount(muxB)
		reqB := httptest.NewRequest(http.MethodGet, "/api/v0/security/cve/CVE-2024-3094/correlation", nil)
		reqB.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		recB := httptest.NewRecorder()
		muxB.ServeHTTP(recB, reqB)
		var envB struct {
			Data CVECorrelationResponse `json:"data"`
		}
		if err := json.Unmarshal(recB.Body.Bytes(), &envB); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !envB.Data.Summary.CorrelatesCodeAndCloud {
			t.Fatalf("expected correlates_code_and_cloud=true")
		}
		for _, wantCode := range []string{"no_oci_source_label", "no_sbom_attachment", "no_k8s_workload_link", "no_direct_code_to_cloud_artifact_bridge"} {
			if !hasBridgeCode(envB.Data.MissingBridges, wantCode) {
				t.Fatalf("missing expected bridge %q in %+v", wantCode, envB.Data.MissingBridges)
			}
		}
	})
}

func TestCVECorrelationScopedTokenIsolationAndSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	origTracer := queryHandlerTracer
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		queryHandlerTracer = origTracer
		_ = tp.Shutdown(context.Background())
	})

	fg := &fakeCVEGraph{}
	imp := &fakeImpactStore{}
	al := &fakeAlertStore{}
	h := &Handler{
		Neo4j:          fg,
		ImpactFindings: imp,
		SecurityAlerts: al,
		Profile:        querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-allowed"},
		AllowedScopeIDs:      []string{"scope:aws:111122223333"},
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cve/CVE-2024-3094/correlation", nil).WithContext(scopedCtx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(imp.lastFilter.AllowedRepositoryIDs) != 1 || imp.lastFilter.AllowedRepositoryIDs[0] != "repo-allowed" {
		t.Fatalf("impact filter AllowedRepositoryIDs = %v", imp.lastFilter.AllowedRepositoryIDs)
	}
	if len(al.lastFilter.AllowedSourceRepositoryIDs) == 0 {
		t.Fatalf("alert filter AllowedSourceRepositoryIDs empty for scoped caller")
	}
	if len(fg.calls) == 0 || !strings.Contains(fg.calls[0].cypher, "f.scope_id IN $allowed_scope_ids") {
		t.Fatalf("graph call missing scoped predicate: %+v", fg.calls)
	}
	foundSpan := false
	for _, s := range recorder.Ended() {
		if s.Name() == telemetry.SpanQuerySecurityCVECorrelation {
			foundSpan = true
			break
		}
	}
	if !foundSpan {
		t.Fatalf("expected span %q", telemetry.SpanQuerySecurityCVECorrelation)
	}
}

func TestCVECorrelationSupportsUnavailableReturns503RetryAfter(t *testing.T) {
	t.Parallel()

	h := &Handler{
		Neo4j:          &fakeCVEGraph{},
		ImpactFindings: &fakeImpactStore{err: impact.ErrFindingSupportsUnavailable},
		Profile:        querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cve/CVE-2024-3094/correlation", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") != "30" {
		t.Fatalf("Retry-After = %q, want 30", rec.Header().Get("Retry-After"))
	}
}

func hasBridgeCode(bridges []MissingBridge, code string) bool {
	for _, b := range bridges {
		if b.Code == code {
			return true
		}
	}
	return false
}
