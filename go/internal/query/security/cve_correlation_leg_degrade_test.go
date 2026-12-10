// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/jackc/pgx/v5/pgconn"
)

func legDegradeImpactRows() []impact.FindingRow {
	rows := make([]impact.FindingRow, 0, 3)
	for i := 1; i <= 3; i++ {
		digest := fmt.Sprintf("sha256:%064d", i)
		rows = append(rows, impact.FindingRow{
			FindingID:     fmt.Sprintf("finding-%d", i),
			CVEID:         "CVE-2024-3094",
			RepositoryID:  fmt.Sprintf("repo-%d", i),
			SubjectDigest: digest,
			PackageName:   "openssl",
			Status:        "affected_exact",
		})
	}
	return rows
}

func serveLegDegradeCorrelation(t *testing.T, h *Handler) (int, CVECorrelationResponse) {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cve/CVE-2024-3094/correlation", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var env struct {
		Data CVECorrelationResponse `json:"data"`
	}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v; body=%s", err, rec.Body.String())
		}
	}
	return rec.Code, env.Data
}

// TestCVECorrelationBatchesContainerAndSBOMStoreCalls proves the
// containers/SBOM legs issue at most one batched call per anchor kind
// (digests, repositories) instead of one call per digest and per repo, and
// that correlation opts out of the per-call missing-evidence probe it never
// reads (#12439).
func TestCVECorrelationBatchesContainerAndSBOMStoreCalls(t *testing.T) {
	t.Parallel()
	containers := &fakeContainerStore{}
	sboms := &fakeSBOMStore{}
	h := &Handler{
		Neo4j:                    &fakeCVEGraph{},
		ImpactFindings:           &fakeImpactStore{rows: legDegradeImpactRows()},
		ContainerImageIdentities: containers,
		SBOMAttachments:          sboms,
		Profile:                  querycontract.ProfileLocalAuthoritative,
	}
	code, _ := serveLegDegradeCorrelation(t, h)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if len(containers.filters) > 2 {
		t.Fatalf("container store calls = %d, want <= 2 batched calls; filters=%+v", len(containers.filters), containers.filters)
	}
	if len(sboms.filters) > 2 {
		t.Fatalf("sbom store calls = %d, want <= 2 batched calls; filters=%+v", len(sboms.filters), sboms.filters)
	}
	sawDigestBatch, sawRepoBatch := false, false
	for _, f := range sboms.filters {
		if len(f.SubjectDigests) == 3 {
			sawDigestBatch = true
		}
		if len(f.RepositoryIDs) == 3 {
			sawRepoBatch = true
		}
		if !f.SkipMissingEvidence {
			t.Fatalf("correlation SBOM filter must skip missing-evidence probe: %+v", f)
		}
		if f.SubjectDigest != "" || f.RepositoryID != "" {
			t.Fatalf("correlation must not use single-anchor SBOM filters: %+v", f)
		}
	}
	if !sawDigestBatch || !sawRepoBatch {
		t.Fatalf("sbom filters missing batches (digest=%v repo=%v): %+v", sawDigestBatch, sawRepoBatch, sboms.filters)
	}
	sawDigestBatch, sawRepoBatch = false, false
	for _, f := range containers.filters {
		if len(f.Digests) == 3 {
			sawDigestBatch = true
		}
		if len(f.SourceRepositoryIDs) == 3 {
			sawRepoBatch = true
		}
		if f.Digest != "" || f.SourceRepositoryID != "" {
			t.Fatalf("correlation must not use single-anchor container filters: %+v", f)
		}
	}
	if !sawDigestBatch || !sawRepoBatch {
		t.Fatalf("container filters missing batches (digest=%v repo=%v): %+v", sawDigestBatch, sawRepoBatch, containers.filters)
	}
}

// TestCVECorrelationDegradesOnSBOMLegTimeout proves a failing SBOM leg
// returns 200 with the remaining sections and an explicit missing bridge
// instead of aborting the whole correlation with a 500 (#12439).
func TestCVECorrelationDegradesOnSBOMLegTimeout(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j:                    &fakeCVEGraph{},
		ImpactFindings:           &fakeImpactStore{rows: legDegradeImpactRows()},
		ContainerImageIdentities: &fakeContainerStore{},
		SBOMAttachments: &fakeSBOMStore{
			err: fmt.Errorf("load sbom attestation attachment missing evidence: %w", context.DeadlineExceeded),
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	code, data := serveLegDegradeCorrelation(t, h)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200 on SBOM leg timeout", code)
	}
	if len(data.CodeImpact) != 3 {
		t.Fatalf("code_impact = %+v, want remaining sections preserved", data.CodeImpact)
	}
	if !hasBridgeCode(data.MissingBridges, "store_timeout") {
		t.Fatalf("missing_bridges = %+v, want store_timeout bridge", data.MissingBridges)
	}
	for _, b := range data.MissingBridges {
		if b.Code == "store_timeout" && b.Stage != "containers_and_sboms" {
			t.Fatalf("store_timeout bridge stage = %q, want containers_and_sboms", b.Stage)
		}
	}
}

// TestCVECorrelationDegradesOnContainerLegError proves a generic container
// leg failure maps to a store_error bridge and still returns SBOM results.
func TestCVECorrelationDegradesOnContainerLegError(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j:          &fakeCVEGraph{},
		ImpactFindings: &fakeImpactStore{rows: legDegradeImpactRows()},
		ContainerImageIdentities: &fakeContainerStore{
			err: errors.New("container identity store unavailable"),
		},
		SBOMAttachments: &fakeSBOMStore{
			page: supplychain.SBOMAttestationAttachmentPage{
				Attachments: []supplychain.SBOMAttestationAttachmentRow{
					{AttachmentID: "att-1", SubjectDigest: "sha256:abc", AttachmentStatus: "attached"},
				},
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	code, data := serveLegDegradeCorrelation(t, h)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200 on container leg error", code)
	}
	if !hasBridgeCode(data.MissingBridges, "store_error") {
		t.Fatalf("missing_bridges = %+v, want store_error bridge", data.MissingBridges)
	}
	if len(data.ContainersAndSBOMs.SBOMAttachments) == 0 {
		t.Fatalf("sbom attachments lost when container leg failed: %+v", data.ContainersAndSBOMs)
	}
}

// TestCVECorrelationDegradesOnStatementTimeout57014 proves the live
// incident shape — a server-side Postgres statement_timeout surfacing as
// SQLSTATE 57014 through pgconn, wrapped by the store, carrying neither a
// context deadline nor a net timeout — still maps to store_timeout.
func TestCVECorrelationDegradesOnStatementTimeout57014(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j:                    &fakeCVEGraph{},
		ImpactFindings:           &fakeImpactStore{rows: legDegradeImpactRows()},
		ContainerImageIdentities: &fakeContainerStore{},
		SBOMAttachments: &fakeSBOMStore{
			err: fmt.Errorf("load sbom attestation attachment missing evidence: %w",
				&pgconn.PgError{Severity: "ERROR", Code: "57014", Message: "canceling statement due to statement timeout"}),
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	code, data := serveLegDegradeCorrelation(t, h)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200 on statement timeout", code)
	}
	if !hasBridgeCode(data.MissingBridges, "store_timeout") {
		t.Fatalf("missing_bridges = %+v, want store_timeout for SQLSTATE 57014", data.MissingBridges)
	}
	if hasBridgeCode(data.MissingBridges, "store_error") {
		t.Fatalf("missing_bridges = %+v, SQLSTATE 57014 must not label store_error", data.MissingBridges)
	}
}

// TestCVECorrelationDegradesOnBothLegsFailing proves both store legs failing
// still returns 200 with two explicit bridges and the remaining sections.
func TestCVECorrelationDegradesOnBothLegsFailing(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j:          &fakeCVEGraph{},
		ImpactFindings: &fakeImpactStore{rows: legDegradeImpactRows()},
		ContainerImageIdentities: &fakeContainerStore{
			err: errors.New("container identity store unavailable"),
		},
		SBOMAttachments: &fakeSBOMStore{
			err: errors.New("sbom attachment store unavailable"),
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	code, data := serveLegDegradeCorrelation(t, h)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200 when both legs fail", code)
	}
	if len(data.CodeImpact) != 3 {
		t.Fatalf("code_impact = %+v, want remaining sections preserved", data.CodeImpact)
	}
	storeErrors := 0
	for _, b := range data.MissingBridges {
		if b.Stage == "containers_and_sboms" && b.Code == "store_error" {
			storeErrors++
		}
	}
	if storeErrors != 2 {
		t.Fatalf("store_error bridges = %d, want 2 (one per failed leg); all=%+v", storeErrors, data.MissingBridges)
	}
}

// TestCVECorrelationDegradesOnNetTimeout proves a network-level timeout from
// a store leg classifies as store_timeout, not store_error.
func TestCVECorrelationDegradesOnNetTimeout(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j:                    &fakeCVEGraph{},
		ImpactFindings:           &fakeImpactStore{rows: legDegradeImpactRows()},
		ContainerImageIdentities: &fakeContainerStore{},
		SBOMAttachments: &fakeSBOMStore{
			err: fmt.Errorf("query sbom attachments: %w", &net.DNSError{IsTimeout: true, Name: "postgres"}),
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	code, data := serveLegDegradeCorrelation(t, h)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200 on net timeout", code)
	}
	if !hasBridgeCode(data.MissingBridges, "store_timeout") {
		t.Fatalf("missing_bridges = %+v, want store_timeout for net.Error timeout", data.MissingBridges)
	}
	if hasBridgeCode(data.MissingBridges, "store_error") {
		t.Fatalf("missing_bridges = %+v, net timeout must not label store_error", data.MissingBridges)
	}
}

// TestFetchContainerImagesWrapsGraphFailure proves a Neo4j failure in the
// container leg is wrapped so the degrade log names the graph backend
// instead of attributing the failure to the Postgres store read, while
// timeout classification still unwraps through the wrap (#12439).
func TestFetchContainerImagesWrapsGraphFailure(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("neo4j unavailable")
	h := &Handler{
		Neo4j: &fakeCVEGraph{handler: func(string, map[string]any) ([]map[string]any, error) {
			return nil, sentinel
		}},
		ContainerImageIdentities: &fakeContainerStore{},
	}
	_, _, err := h.fetchContainerImages(
		context.Background(),
		querycontract.RepositoryAccessFilter{AllScopes: true},
		[]string{"sha256:aaa"}, nil, nil,
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want it to wrap the graph sentinel", err)
	}
	if err == nil || !strings.Contains(err.Error(), "container image graph read") {
		t.Fatalf("err = %v, want graph-read attribution", err)
	}
}

// TestLegFailureBridgeNilHandlerAndLogger proves bridge construction is safe
// on a nil handler and on a handler without a logger, so degrade reporting
// can never panic in place of the original store error.
func TestLegFailureBridgeNilHandlerAndLogger(t *testing.T) {
	t.Parallel()
	var nilHandler *Handler
	bridge := nilHandler.legFailureBridge(context.Background(), "SBOM attachment", errors.New("boom"))
	if bridge.Stage != "containers_and_sboms" || bridge.Code != "store_error" {
		t.Fatalf("nil-handler bridge = %+v, want containers_and_sboms/store_error", bridge)
	}
	noLogger := &Handler{}
	bridge = noLogger.legFailureBridge(context.Background(), "container image identity", context.DeadlineExceeded)
	if bridge.Code != "store_timeout" {
		t.Fatalf("no-logger bridge = %+v, want store_timeout for deadline", bridge)
	}
}
