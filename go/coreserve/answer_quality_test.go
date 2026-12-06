// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const (
	answerQualityScoreRoute        = "/api/v0/answer-quality/score"
	maxAnswerQualityScoreBodyBytes = 1 << 20
)

func mountAnswerQualityScoreMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := coreserve.MountAnswerQualityScore(mux); err != nil {
		t.Fatalf("MountAnswerQualityScore(mux) = %v; want nil", err)
	}
	return mux
}

func sampleAnswerQualityEvidenceMap() map[string]any {
	return map[string]any{
		"version": "answer-quality-scorecard/v1",
		"run_id":  "coreserve-v094-test",
		"prompts": []any{
			map[string]any{
				"id":                   "p1",
				"family":               "code_topic",
				"prompt":               "where is auth enforced",
				"expected_truth_class": "deterministic",
				"required_surfaces":    []any{"api"},
				"results": []any{
					map[string]any{
						"surface":          "api",
						"useful":           true,
						"supported":        true,
						"answer_summary":   "Auth is enforced in WrapCoreAuth.",
						"truth_class":      "deterministic",
						"freshness":        "fresh",
						"citation_handles": []any{"go/internal/query/serve.go:244"},
					},
				},
			},
		},
	}
}

func mustMarshalAnswerQualityJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal answer-quality payload: %v", err)
	}
	return raw
}

// TestMountAnswerQualityScoreNilMux pins the nil-mux refusal on
// MountAnswerQualityScore: a nil mux returns a non-nil error.
func TestMountAnswerQualityScoreNilMux(t *testing.T) {
	t.Parallel()
	if err := coreserve.MountAnswerQualityScore(nil); err == nil {
		t.Fatal("MountAnswerQualityScore(nil) = nil; want a non-nil error")
	}
}

// TestMountAnswerQualityScoreTwicePanics proves mounting answer-quality score
// twice on one mux collides on http.ServeMux pattern registration.
func TestMountAnswerQualityScoreTwicePanics(t *testing.T) {
	t.Parallel()
	mux := mountAnswerQualityScoreMux(t)
	defer func() {
		if recover() == nil {
			t.Fatal("second MountAnswerQualityScore(mux) did not panic")
		}
	}()
	_ = coreserve.MountAnswerQualityScore(mux)
}

// TestMountAnswerQualityScoreRouteAndMethodIsolation proves
// MountAnswerQualityScore exposes ONLY POST /api/v0/answer-quality/score:
// GET answers 405 with Allow: POST, while sibling CLI-support routes,
// trailing slash, /readyz, and /api/v0/surface-inventory stay 404.
func TestMountAnswerQualityScoreRouteAndMethodIsolation(t *testing.T) {
	t.Parallel()
	mux := mountAnswerQualityScoreMux(t)

	getRec := serveComposeMux(t, mux, http.MethodGet, answerQualityScoreRoute, nil, eshuEnvelopeMIME)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET %s = %d; want 405; body=%s", answerQualityScoreRoute, getRec.Code, getRec.Body.String())
	}
	if allow := getRec.Header().Get("Allow"); !strings.Contains(allow, http.MethodPost) {
		t.Fatalf("GET %s Allow = %q; want POST", answerQualityScoreRoute, allow)
	}

	unmountedRoutes := []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodPost, answerQualityScoreRoute + "/", []byte(`{}`)},
		{http.MethodPost, serviceReportComposeRoute, []byte(`{}`)},
		{http.MethodPost, reportBundleCaptureRoute, []byte(`{}`)},
		{http.MethodPost, reportBundleValidateRoute, []byte(`{}`)},
		{http.MethodPost, "/api/v0/investigation/packet/render", []byte(`{}`)},
		{http.MethodGet, "/readyz", nil},
		{http.MethodGet, "/api/v0/surface-inventory", nil},
	}
	for _, tc := range unmountedRoutes {
		t.Run(tc.method+"_"+tc.path, func(t *testing.T) {
			t.Parallel()
			rec := serveComposeMux(t, mux, tc.method, tc.path, tc.body, eshuEnvelopeMIME)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s = %d; want 404; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}
}

// TestMountAnswerQualityScoreServeContract exercises the real answer-quality
// scorer through coreserve: 200 plain JSON and envelope parity, empty/malformed
// /invalid/unknown-field/trailing-JSON 400s, and >1 MiB 413.
func TestMountAnswerQualityScoreServeContract(t *testing.T) {
	t.Parallel()
	mux := mountAnswerQualityScoreMux(t)
	validBody := mustMarshalAnswerQualityJSON(t, sampleAnswerQualityEvidenceMap())

	unknownFieldMap := sampleAnswerQualityEvidenceMap()
	unknownFieldMap["unknown_field"] = 1
	unknownFieldBody := mustMarshalAnswerQualityJSON(t, unknownFieldMap)

	oversizeBody := mustMarshalAnswerQualityJSON(t, map[string]any{
		"version": "answer-quality-scorecard/v1",
		"run_id":  strings.Repeat("z", maxAnswerQualityScoreBodyBytes+1),
		"prompts": []any{},
	})

	t.Run("200_plain_and_envelope_parity", func(t *testing.T) {
		t.Parallel()

		plainEmpty := serveComposeMux(t, mux, http.MethodPost, answerQualityScoreRoute, validBody, "")
		plainJSON := serveComposeMux(t, mux, http.MethodPost, answerQualityScoreRoute, validBody, applicationJSONMIME)
		envRec := serveComposeMux(t, mux, http.MethodPost, answerQualityScoreRoute, validBody, eshuEnvelopeMIME)

		for label, rec := range map[string]*struct {
			code int
			ct   string
			body string
		}{
			"plain_empty": {plainEmpty.Code, plainEmpty.Header().Get("Content-Type"), plainEmpty.Body.String()},
			"plain_json":  {plainJSON.Code, plainJSON.Header().Get("Content-Type"), plainJSON.Body.String()},
			"envelope":    {envRec.Code, envRec.Header().Get("Content-Type"), envRec.Body.String()},
		} {
			if rec.code != http.StatusOK {
				t.Fatalf("%s status = %d; want 200; body=%s", label, rec.code, rec.body)
			}
			if rec.ct != "application/json; charset=utf-8" {
				t.Fatalf("%s Content-Type = %q; want application/json; charset=utf-8", label, rec.ct)
			}
		}

		var plainEmptyObj, plainJSONObj map[string]any
		if err := json.Unmarshal(plainEmpty.Body.Bytes(), &plainEmptyObj); err != nil {
			t.Fatalf("decode plain_empty verdict: %v; body=%s", err, plainEmpty.Body.String())
		}
		if err := json.Unmarshal(plainJSON.Body.Bytes(), &plainJSONObj); err != nil {
			t.Fatalf("decode plain_json verdict: %v; body=%s", err, plainJSON.Body.String())
		}
		if _, wrapped := plainEmptyObj["data"]; wrapped {
			t.Fatalf("plain_empty response unexpectedly carried envelope data wrapper: %s", plainEmpty.Body.String())
		}
		if !reflect.DeepEqual(plainEmptyObj, plainJSONObj) {
			t.Fatalf("plain_empty and plain_json verdicts differ:\nplain_empty=%#v\nplain_json=%#v", plainEmptyObj, plainJSONObj)
		}

		var env struct {
			Data  map[string]any `json:"data"`
			Error any            `json:"error"`
		}
		if err := json.Unmarshal(envRec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode envelope verdict: %v; body=%s", err, envRec.Body.String())
		}
		if env.Error != nil || env.Data == nil {
			t.Fatalf("unexpected envelope response: %+v; body=%s", env, envRec.Body.String())
		}
		if !reflect.DeepEqual(env.Data, plainJSONObj) {
			t.Fatalf("envelope data and plain verdict differ:\nenv=%#v\nplain=%#v", env.Data, plainJSONObj)
		}

		var verdict struct {
			Version      string `json:"version"`
			RunID        string `json:"run_id"`
			Pass         bool   `json:"pass"`
			Score        int    `json:"score"`
			Criteria     []any  `json:"criteria"`
			PromptScores []any  `json:"prompt_scores"`
		}
		if err := json.Unmarshal(plainJSON.Body.Bytes(), &verdict); err != nil {
			t.Fatalf("decode typed verdict: %v", err)
		}
		if verdict.Version != "answer-quality-scorecard/v1" || verdict.RunID != "coreserve-v094-test" ||
			len(verdict.Criteria) == 0 || len(verdict.PromptScores) != 1 || verdict.Score <= 0 {
			t.Fatalf("unexpected verdict shape: %+v; body=%s", verdict, plainJSON.Body.String())
		}
	})

	errorCases := []struct {
		name       string
		body       []byte
		accept     string
		wantStatus int
		wantDetail string
	}{
		{
			name:       "empty_body_plain",
			body:       nil,
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "empty_body_envelope",
			body:       nil,
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "malformed_json_plain",
			body:       []byte(`{"version":`),
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "malformed_json_envelope",
			body:       []byte(`{"version":`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "invalid_empty_object_plain",
			body:       []byte(`{}`),
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "invalid_empty_object_envelope",
			body:       []byte(`{}`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_field_plain",
			body:       unknownFieldBody,
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_field_envelope",
			body:       unknownFieldBody,
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "trailing_json_plain",
			body:       append(append([]byte(nil), validBody...), " {}"...),
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "request body must hold one JSON object",
		},
		{
			name:       "trailing_json_envelope",
			body:       append(append([]byte(nil), validBody...), " {}"...),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "request body must hold one JSON object",
		},
		{
			name:       "oversize_over_1MiB_plain",
			body:       oversizeBody,
			accept:     applicationJSONMIME,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "oversize_over_1MiB_envelope",
			body:       oversizeBody,
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := serveComposeMux(t, mux, http.MethodPost, answerQualityScoreRoute, tc.body, tc.accept)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d; want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertReportBundleErrorShape(t, rec.Body.Bytes(), tc.accept, tc.wantDetail)
		})
	}
}
