// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package render

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

func serveRender(t *testing.T, method, target string, body []byte, accept string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	if err := Mount(mux); err != nil {
		t.Fatalf("Mount(mux) error = %v", err)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func samplePacket() packet.InvestigationEvidencePacket {
	return packet.InvestigationEvidencePacket{
		Schema:   packet.InvestigationEvidencePacketSchema,
		PacketID: "packet-render-test-001",
		Identity: packet.PacketIdentity{
			Family:  packet.InvestigationFamilySupplyChainImpact,
			Subject: map[string]string{"finding_id": "F-1"},
			Basis:   packet.PacketBasisDeterministic,
		},
		Truth: &querycontract.TruthEnvelope{
			Level:     querycontract.TruthLevelExact,
			Basis:     querycontract.TruthBasisAuthoritativeGraph,
			Freshness: querycontract.TruthFreshness{State: querycontract.FreshnessFresh},
		},
		Freshness: querycontract.TruthFreshness{State: querycontract.FreshnessFresh},
	}
}

func requireBadRequest(t *testing.T, body []byte, code int, label string) {
	t.Helper()
	if code != http.StatusBadRequest {
		t.Fatalf("%s: status = %d, want 400; body=%s", label, code, body)
	}
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("%s: decode error envelope: %v", label, err)
	}
	if envelope.Error == nil || envelope.Error.Code != querycontract.ErrorCodeInvalidArgument {
		t.Fatalf("%s: error = %+v, want invalid_argument", label, envelope.Error)
	}
}

func TestMountRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := Mount(nil); err == nil {
		t.Fatal("Mount(nil) = nil, want non-nil error")
	}
}

func TestMountRegistersOnlyRenderRoute(t *testing.T) {
	t.Parallel()
	t.Run("GET method rejected with 405", func(t *testing.T) {
		t.Parallel()
		rec := serveRender(t, http.MethodGet, "/api/v0/investigation/packet/render", nil, "")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
	})
	t.Run("unrelated support route stays 404", func(t *testing.T) {
		t.Parallel()
		rec := serveRender(t, http.MethodPost, "/api/v0/service/report/compose", []byte(`{}`), "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestRenderMatchesLocalRenderAndContentType(t *testing.T) {
	t.Parallel()
	cases := map[packet.InvestigationPacketFormat]string{
		packet.InvestigationPacketFormatJSON:     "application/json; charset=utf-8",
		packet.InvestigationPacketFormatMarkdown: "text/markdown; charset=utf-8",
		packet.InvestigationPacketFormatHTML:     "text/html; charset=utf-8",
	}
	for format, wantContentType := range cases {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			pkt := samplePacket()
			want, err := packet.RenderInvestigationPacket(pkt, format)
			if err != nil {
				t.Fatalf("local render: %v", err)
			}
			rec := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render",
				mustJSON(t, Request{Packet: pkt, Format: string(format)}), "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != wantContentType {
				t.Fatalf("Content-Type = %q, want %q", got, wantContentType)
			}
			if got := rec.Body.Bytes(); !bytes.Equal(got, want) {
				t.Fatalf("rendered bytes differ from local:\n got: %q\nwant: %q", got, want)
			}
		})
	}
}

func TestRenderEmptyFormatDefaultsJSON(t *testing.T) {
	t.Parallel()
	pkt := samplePacket()
	implicit := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render",
		mustJSON(t, Request{Packet: pkt}), querycontract.EnvelopeMIMEType)
	if implicit.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", implicit.Code, implicit.Body.String())
	}
	if got := implicit.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want application/json; charset=utf-8", got)
	}
	explicit := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render",
		mustJSON(t, Request{Packet: pkt, Format: "json"}), querycontract.EnvelopeMIMEType)
	if !bytes.Equal(implicit.Body.Bytes(), explicit.Body.Bytes()) {
		t.Fatal("empty format rendered differently from explicit json")
	}
}

func TestRenderRejectsUnknownFormat(t *testing.T) {
	t.Parallel()
	rec := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render",
		mustJSON(t, Request{Packet: samplePacket(), Format: "pdf"}), querycontract.EnvelopeMIMEType)
	requireBadRequest(t, rec.Body.Bytes(), rec.Code, "unknown format")
}

func TestRenderRejectsMissingPacket(t *testing.T) {
	t.Parallel()
	for name, body := range map[string][]byte{
		"empty object": []byte(`{}`),
		"format only":  mustJSON(t, Request{Format: "json"}),
		"null packet":  []byte(`{"packet":null}`),
		"empty packet": []byte(`{"packet":{}}`),
		"nil body":     nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render", body, querycontract.EnvelopeMIMEType)
			requireBadRequest(t, rec.Body.Bytes(), rec.Code, name)
		})
	}
}

func TestRenderRejectsBadShapes(t *testing.T) {
	t.Parallel()
	pkt := samplePacket()
	t.Run("unknown field", func(t *testing.T) {
		t.Parallel()
		var obj map[string]any
		if err := json.Unmarshal(mustJSON(t, Request{Packet: pkt}), &obj); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		obj["zzz_undeclared_field"] = 1
		rec := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render",
			mustJSON(t, obj), querycontract.EnvelopeMIMEType)
		requireBadRequest(t, rec.Body.Bytes(), rec.Code, "unknown field")
	})
	t.Run("trailing value", func(t *testing.T) {
		t.Parallel()
		body := append(mustJSON(t, Request{Packet: pkt}), " {}"...)
		rec := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render", body, querycontract.EnvelopeMIMEType)
		requireBadRequest(t, rec.Body.Bytes(), rec.Code, "trailing value")
	})
	t.Run("malformed json", func(t *testing.T) {
		t.Parallel()
		rec := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render",
			[]byte(`{"packet":`), querycontract.EnvelopeMIMEType)
		requireBadRequest(t, rec.Body.Bytes(), rec.Code, "malformed json")
	})
}

func TestRenderRejectsOversizeBody(t *testing.T) {
	t.Parallel()
	rec := serveRender(t, http.MethodPost, "/api/v0/investigation/packet/render",
		mustJSON(t, Request{
			Packet: samplePacket(),
			Format: strings.Repeat("f", MaxBodyBytes+1),
		}), querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413; body=%s", rec.Code, rec.Body.String())
	}
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if envelope.Error == nil || envelope.Error.Code != querycontract.ErrorCodeInvalidArgument {
		t.Fatalf("error = %+v, want invalid_argument", envelope.Error)
	}
}

// TestImportClosureAllowsOnlyStdlibAndPacketContract pins the minimal closure
// invariant so coreserve can expose packet rendering without pulling
// answerquality, reportbundle, or serviceintel into its dependency graph.
func TestImportClosureAllowsOnlyStdlibAndPacketContract(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	allowed := map[string]bool{
		"github.com/eshu-hq/eshu/go/internal/query/querycontract":        true,
		"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet": true,
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Clean(name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range file.Imports {
			importPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, name, err)
			}
			firstSegment := strings.SplitN(importPath, "/", 2)[0]
			if !strings.Contains(firstSegment, ".") {
				continue // standard library
			}
			if !allowed[importPath] {
				t.Errorf("%s imports disallowed non-stdlib package %q", name, importPath)
			}
		}
	}
}
