// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package docs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract/openapispec"
	"github.com/eshu-hq/eshu/go/internal/doctruth"
)

func TestHTTPEndpointTruthIncludesMountedNonOpenAPIRoutes(t *testing.T) {
	t.Parallel()

	endpoints := map[string]struct{}{}
	for _, endpoint := range HTTPEndpointTruth() {
		endpoints[endpoint.Method+" "+endpoint.Path] = struct{}{}
	}
	for _, want := range []string{
		"GET /api/v0/docs",
		"GET /api/v0/redoc",
		"GET /health",
		"GET /sse",
		"POST /mcp/message",
		"GET /healthz",
		"GET /readyz",
		"GET /admin/status",
		"POST /admin/replay",
		"POST /admin/refinalize",
		"GET /metrics",
	} {
		if _, ok := endpoints[want]; !ok {
			t.Fatalf("HTTPEndpointTruth() missing %s", want)
		}
	}
}

func TestInventoryFreshnessHintSeparatesImageTruthSources(t *testing.T) {
	t.Parallel()

	documents := []doctruth.DocumentInput{{
		Path:       "README.md",
		SourceURI:  "file:///repo/README.md",
		RevisionID: "sha256:doc",
	}}
	local := InventoryFreshnessHint(documents, 256*1024, 50, "local")
	api := InventoryFreshnessHint(documents, 256*1024, 50, "api")
	if local == api {
		t.Fatalf("freshness local = freshness api = %q, want image truth source in fingerprint", local)
	}
}

func TestNormalizeImageTruthModeDefaultsToAuto(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		in   string
		want string
	}{
		{in: "", want: "auto"},
		{in: "   ", want: "auto"},
		{in: "API", want: "api"},
		{in: " Local ", want: "local"},
		{in: "nonsense", want: "nonsense"},
	} {
		if got := NormalizeImageTruthMode(tc.in); got != tc.want {
			t.Fatalf("NormalizeImageTruthMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestVerifyUsesOpenAPISpecContractRoutes(t *testing.T) {
	t.Parallel()

	specEndpoints := endpointTruthFromOpenAPI(openapispec.Spec())
	if len(specEndpoints) == 0 {
		t.Fatal("endpointTruthFromOpenAPI(openapispec.Spec()) returned no endpoints")
	}
	mounted := map[string]struct{}{}
	for _, ep := range HTTPEndpointTruth() {
		mounted[ep.Method+" "+ep.Path] = struct{}{}
	}
	for _, ep := range specEndpoints {
		key := ep.Method + " " + ep.Path
		if _, ok := mounted[key]; !ok {
			t.Fatalf("HTTPEndpointTruth() missing openapispec route %s", key)
		}
	}

	dir := t.TempDir()
	docPath := filepath.Join(dir, "api.md")
	if err := os.WriteFile(docPath, []byte("# API\n\nCall `GET /api/v0/openapi.json` for the schema.\n"), 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}
	res, err := Verify(context.Background(), VerifyOptions{
		Path:             dir,
		Limit:            10,
		MaxDocumentBytes: 64 * 1024,
		ImageTruth:       "local",
	}, Deps{})
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if res.Verification.Summary.DocumentsScanned != 1 {
		t.Fatalf("DocumentsScanned = %d, want 1", res.Verification.Summary.DocumentsScanned)
	}
	if res.Verification.Summary.Contradicted != 0 {
		t.Fatalf("Contradicted = %d, want 0 (findings=%+v)", res.Verification.Summary.Contradicted, res.Verification.Findings)
	}
}
