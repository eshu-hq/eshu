// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package support

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/answerquality"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reportbundle"
)

// withNestedUnknownField injects one undeclared field into the nested
// object (or array element, for a numeric segment) an encoded request
// carries at path, so the nested strict-decode tests pin the
// DisallowUnknownFields contract below the top level (#11766 review,
// PR #12278): the published request schemas now close these nested
// objects, and the handler must answer 400 for the same key the
// schema refuses.
func withNestedUnknownField(t *testing.T, raw []byte, path ...any) []byte {
	t.Helper()
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	node := root
	for _, segment := range path {
		switch step := segment.(type) {
		case string:
			obj, ok := node.(map[string]any)
			if !ok {
				t.Fatalf("path segment %q: node is %T, want object", step, node)
			}
			node = obj[step]
		case int:
			arr, ok := node.([]any)
			if !ok || step >= len(arr) {
				t.Fatalf("path index %d: node is %T, want array with that element", step, node)
			}
			node = arr[step]
		default:
			t.Fatalf("path segment %T, want string or int", segment)
		}
	}
	obj, ok := node.(map[string]any)
	if !ok {
		t.Fatalf("nested target is %T, want object", node)
	}
	obj["zzz_undeclared_field"] = 1
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("re-encode request: %v", err)
	}
	return out
}

// TestEndpointsRejectNestedUnknownFields pins the nested half of the
// strict-decode contract on all five CLI-support routes: a
// contract-valid body (the samples every parity test uses) answers
// 200, and the same body with one undeclared key inside a nested
// struct-shaped object answers 400 — the behavior the now-closed
// nested OpenAPI schemas advertise. Genuinely open map interiors
// (compose dossier, capture envelope.data) still accept caller keys.
func TestEndpointsRejectNestedUnknownFields(t *testing.T) {
	t.Parallel()

	pkt := samplePacket()
	dossier, truth := sampleDossier()
	capture := sampleCaptureInput()
	bundle, err := reportbundle.Capture(sampleCaptureInput())
	if err != nil {
		t.Fatalf("local capture: %v", err)
	}
	evidence := sampleEvidence()
	evidence.Prompts[0].Results = []answerquality.SurfaceResult{{
		Surface: answerquality.SurfaceAPI, Useful: true, Supported: true,
		AnswerSummary: "auth is enforced in middleware", TruthClass: "deterministic", Freshness: "current",
	}}

	for _, tc := range []struct {
		name       string
		route      string
		good       []byte
		nestedPath []any
	}{
		{
			"render packet.truth.freshness", "/api/v0/investigation/packet/render",
			mustJSON(t, RenderRequest{Packet: pkt}),
			[]any{"packet", "truth", "freshness"},
		},
		{
			"render packet.identity", "/api/v0/investigation/packet/render",
			mustJSON(t, RenderRequest{Packet: pkt}),
			[]any{"packet", "identity"},
		},
		{
			"compose truth.freshness", "/api/v0/service/report/compose",
			mustJSON(t, ComposeRequest{Dossier: dossier, Truth: truth}),
			[]any{"truth", "freshness"},
		},
		{
			"capture envelope.truth", "/api/v0/report/bundle/capture",
			mustJSON(t, capture),
			[]any{"envelope", "truth"},
		},
		{
			"validate bundle.query", "/api/v0/report/bundle/validate",
			mustJSON(t, ValidateRequest{Bundle: bundle}),
			[]any{"bundle", "query"},
		},
		{
			"validate bundle.response.truth.freshness", "/api/v0/report/bundle/validate",
			mustJSON(t, ValidateRequest{Bundle: bundle}),
			[]any{"bundle", "response", "truth", "freshness"},
		},
		{
			"score prompts[]", "/api/v0/answer-quality/score",
			mustJSON(t, evidence),
			[]any{"prompts", 0},
		},
		{
			"score prompts[].results[]", "/api/v0/answer-quality/score",
			mustJSON(t, evidence),
			[]any{"prompts", 0, "results", 0},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			good := serveRequest(t, http.MethodPost, tc.route, tc.good, querycontract.EnvelopeMIMEType)
			if good.Code != http.StatusOK {
				t.Fatalf("contract-valid body: status = %d, want 200; body=%s", good.Code, good.Body.String())
			}
			bad := serveRequest(t, http.MethodPost, tc.route,
				withNestedUnknownField(t, tc.good, tc.nestedPath...), querycontract.EnvelopeMIMEType)
			requireBadRequest(t, bad.Body.Bytes(), bad.Code, tc.name+" nested unknown field")
		})
	}

	// Open map interiors: caller keys inside compose dossier and
	// capture envelope.data ride map[string]any / any decoders, so
	// the same injected key must still answer 200.
	t.Run("open interiors stay open", func(t *testing.T) {
		t.Parallel()
		compose := serveRequest(t, http.MethodPost, "/api/v0/service/report/compose",
			withNestedUnknownField(t, mustJSON(t, ComposeRequest{Dossier: dossier, Truth: truth}), "dossier"),
			querycontract.EnvelopeMIMEType)
		if compose.Code != http.StatusOK {
			t.Fatalf("dossier interior key: status = %d, want 200; body=%s", compose.Code, compose.Body.String())
		}
		captured := serveRequest(t, http.MethodPost, "/api/v0/report/bundle/capture",
			withNestedUnknownField(t, mustJSON(t, capture), "envelope", "data"),
			querycontract.EnvelopeMIMEType)
		if captured.Code != http.StatusOK {
			t.Fatalf("envelope.data interior key: status = %d, want 200; body=%s", captured.Code, captured.Body.String())
		}
	})

	// A bundle whose response error carries profiles decodes: the
	// validate schema now names the field the handler always
	// accepted (querycontract.ErrorEnvelope.Profiles).
	t.Run("validate accepts error profiles", func(t *testing.T) {
		t.Parallel()
		withProfiles := bundle
		withProfiles.Response.Error = &querycontract.ErrorEnvelope{
			Code: querycontract.ErrorCodeUnsupportedCapability, Message: "nope",
			Profiles: &querycontract.ErrorProfiles{Current: "local_lightweight", Required: "production"},
		}
		rec := serveRequest(t, http.MethodPost, "/api/v0/report/bundle/validate",
			mustJSON(t, ValidateRequest{Bundle: withProfiles}), querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("error profiles body: status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		bad := serveRequest(t, http.MethodPost, "/api/v0/report/bundle/validate",
			withNestedUnknownField(t, mustJSON(t, ValidateRequest{Bundle: withProfiles}), "bundle", "response", "error", "profiles"),
			querycontract.EnvelopeMIMEType)
		requireBadRequest(t, bad.Body.Bytes(), bad.Code, "validate error.profiles nested unknown field")
	})
}
