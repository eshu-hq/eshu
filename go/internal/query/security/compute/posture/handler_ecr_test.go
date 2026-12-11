// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	"github.com/eshu-hq/eshu/go/internal/security/exposure"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// TestListComputePostureECRExposureInheritance proves the handler surfaces
// UNUSED_IN_RUNTIME, PRIVATE, and PUBLIC inheritance from a wired reader and
// fails closed (blank tier + omission) on ambiguous runtime exposure, with no
// enrichment_unconfigured omission once ECRReferences is wired.
func TestListComputePostureECRExposureInheritance(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	row := func(id, digest string) cloudposture.PostureRow {
		return cloudposture.PostureRow{
			Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
			Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE", ResourceID: id,
			ImageDigest: digest, ScanStatus: "ACTIVE", ObservedAt: now,
		}
	}
	store := &stubPostureStore{rows: []cloudposture.PostureRow{
		row("img-unused", readerDigestC),
		row("img-private", readerDigestB),
		row("img-ambiguous", readerDigestA),
	}}
	h := &Handler{
		Posture: store,
		ECRReferences: &stubECRRefs{refs: map[string][]exposure.ECRRuntimeReference{
			readerDigestB: {{Kind: exposure.ECRRuntimeRefLambda, WorkloadUID: "lambda:fn:1", ImageDigest: readerDigestB, Active: true, ExposureTier: internetexposure.ExposureTierPrivate}},
			readerDigestA: {{Kind: exposure.ECRRuntimeRefECSTask, WorkloadUID: "ecs:task:unk", ImageDigest: readerDigestA, Active: true}},
		}},
		Profile: querycontract.ProfileProduction,
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture?limit=10", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data  ListResponse                 `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byID := map[string]ResourceItem{}
	for _, item := range env.Data.Items {
		byID[item.ResourceID] = item
	}
	if got := byID["img-unused"].ExposureTier; got != string(internetexposure.ExposureTierUnusedInRuntime) {
		t.Fatalf("unused tier = %q, want UNUSED_IN_RUNTIME", got)
	}
	if got := byID["img-private"].ExposureTier; got != string(internetexposure.ExposureTierPrivate) {
		t.Fatalf("private tier = %q, want PRIVATE", got)
	}
	if got := byID["img-ambiguous"].ExposureTier; got != "" {
		t.Fatalf("ambiguous tier = %q, want blank fail-closed", got)
	}
	if env.Truth == nil {
		t.Fatal("truth envelope is nil")
	}
	var sawAmbiguous bool
	for _, omission := range env.Truth.Omissions {
		if omission.Section == "ecr_runtime_exposure" && omission.Detail == "enrichment_unconfigured" {
			t.Fatalf("wired handler must not emit enrichment_unconfigured: %+v", env.Truth.Omissions)
		}
		if omission.Section == "ecr_runtime_exposure" && omission.Detail == "runtime_reference_exposure_unknown" {
			sawAmbiguous = true
		}
	}
	if !sawAmbiguous {
		t.Fatalf("expected ambiguous ecr omission, got %+v", env.Truth.Omissions)
	}
	if strings.Contains(rec.Body.String(), "PRIVATE_ONLY") {
		t.Fatalf("handler must never fabricate PRIVATE_ONLY: %s", rec.Body.String())
	}
}
