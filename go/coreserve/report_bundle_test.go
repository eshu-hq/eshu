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
	reportBundleCaptureRoute         = "/api/v0/report/bundle/capture"
	reportBundleValidateRoute        = "/api/v0/report/bundle/validate"
	applicationJSONMIME              = "application/json"
	maxReportBundleCaptureBodyBytes  = 8 << 20
	maxReportBundleValidateBodyBytes = 1 << 20
)

func mountReportBundleCaptureMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := coreserve.MountReportBundleCapture(mux); err != nil {
		t.Fatalf("MountReportBundleCapture(mux) = %v; want nil", err)
	}
	return mux
}

func mountReportBundleValidateMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := coreserve.MountReportBundleValidate(mux); err != nil {
		t.Fatalf("MountReportBundleValidate(mux) = %v; want nil", err)
	}
	return mux
}

func sampleReportBundleCaptureMap() map[string]any {
	return map[string]any{
		"surface": "api",
		"target":  "/api/v0/search/code",
		"method":  "GET",
		"params": map[string]any{
			"q": "auth middleware",
		},
		"profile": "production",
		"envelope": map[string]any{
			"data": map[string]any{
				"repositories": []any{},
			},
			"truth": map[string]any{
				"level": "derived",
				"basis": "hybrid",
				"freshness": map[string]any{
					"state": "fresh",
				},
			},
		},
		"reporter_note": "expected the auth middleware repo",
	}
}

func mustMarshalReportBundleJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal report bundle payload: %v", err)
	}
	return raw
}

func captureSampleBundleRaw(t *testing.T) json.RawMessage {
	t.Helper()
	mux := mountReportBundleCaptureMux(t)
	rec := serveComposeMux(t, mux, http.MethodPost, reportBundleCaptureRoute,
		mustMarshalReportBundleJSON(t, sampleReportBundleCaptureMap()), applicationJSONMIME)
	if rec.Code != http.StatusOK {
		t.Fatalf("capture sample bundle status = %d; want 200; body=%s", rec.Code, rec.Body.String())
	}
	return append(json.RawMessage(nil), rec.Body.Bytes()...)
}

func requireNonEmptyString(t *testing.T, m map[string]any, key string) {
	t.Helper()
	v, ok := m[key].(string)
	if !ok || v == "" {
		t.Fatalf("expected non-empty string for %q; got %#v (%T)", key, m[key], m[key])
	}
}

func assertReportBundleErrorShape(
	t *testing.T,
	body []byte,
	accept string,
	wantDetail string,
) {
	t.Helper()
	if accept == eshuEnvelopeMIME {
		var env struct {
			Data  any `json:"data"`
			Error *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("decode error envelope: %v; body=%s", err, body)
		}
		if env.Data != nil || env.Error == nil || env.Error.Code != "invalid_argument" {
			t.Fatalf("unexpected error envelope: %+v; body=%s", env, body)
		}
		if wantDetail != "" && env.Error.Message != wantDetail {
			t.Fatalf("error.message = %q; want %q", env.Error.Message, wantDetail)
		}
		return
	}
	var plain struct {
		Error  string `json:"error"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &plain); err != nil {
		t.Fatalf("decode plain error: %v; body=%s", err, body)
	}
	if plain.Error == "" || plain.Detail == "" {
		t.Fatalf("unexpected plain error shape: %+v; body=%s", plain, body)
	}
	if wantDetail != "" && plain.Detail != wantDetail {
		t.Fatalf("detail = %q; want %q", plain.Detail, wantDetail)
	}
}

// TestMountReportBundleCaptureNilMux pins the nil-mux refusal on
// MountReportBundleCapture: a nil mux returns a non-nil error.
func TestMountReportBundleCaptureNilMux(t *testing.T) {
	t.Parallel()
	if err := coreserve.MountReportBundleCapture(nil); err == nil {
		t.Fatal("MountReportBundleCapture(nil) = nil; want a non-nil error")
	}
}

// TestMountReportBundleValidateNilMux pins the nil-mux refusal on
// MountReportBundleValidate: a nil mux returns a non-nil error.
func TestMountReportBundleValidateNilMux(t *testing.T) {
	t.Parallel()
	if err := coreserve.MountReportBundleValidate(nil); err == nil {
		t.Fatal("MountReportBundleValidate(nil) = nil; want a non-nil error")
	}
}

// TestMountReportBundleCaptureTwicePanics proves mounting capture twice on one
// mux collides on http.ServeMux pattern registration.
func TestMountReportBundleCaptureTwicePanics(t *testing.T) {
	t.Parallel()
	mux := mountReportBundleCaptureMux(t)
	defer func() {
		if recover() == nil {
			t.Fatal("second MountReportBundleCapture(mux) did not panic")
		}
	}()
	_ = coreserve.MountReportBundleCapture(mux)
}

// TestMountReportBundleValidateTwicePanics proves mounting validate twice on
// one mux collides on http.ServeMux pattern registration.
func TestMountReportBundleValidateTwicePanics(t *testing.T) {
	t.Parallel()
	mux := mountReportBundleValidateMux(t)
	defer func() {
		if recover() == nil {
			t.Fatal("second MountReportBundleValidate(mux) did not panic")
		}
	}()
	_ = coreserve.MountReportBundleValidate(mux)
}

// TestMountReportBundleCaptureRouteAndMethodIsolation proves
// MountReportBundleCapture exposes ONLY POST /api/v0/report/bundle/capture:
// GET answers 405 with Allow: POST, while sibling CLI-support routes (including
// validate), trailing slash, /readyz, and /api/v0/surface-inventory stay 404.
func TestMountReportBundleCaptureRouteAndMethodIsolation(t *testing.T) {
	t.Parallel()
	mux := mountReportBundleCaptureMux(t)

	getRec := serveComposeMux(t, mux, http.MethodGet, reportBundleCaptureRoute, nil, eshuEnvelopeMIME)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET %s = %d; want 405; body=%s", reportBundleCaptureRoute, getRec.Code, getRec.Body.String())
	}
	if allow := getRec.Header().Get("Allow"); !strings.Contains(allow, http.MethodPost) {
		t.Fatalf("GET %s Allow = %q; want POST", reportBundleCaptureRoute, allow)
	}

	unmountedRoutes := []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodPost, reportBundleCaptureRoute + "/", []byte(`{}`)},
		{http.MethodPost, reportBundleValidateRoute, []byte(`{}`)},
		{http.MethodPost, serviceReportComposeRoute, []byte(`{}`)},
		{http.MethodPost, "/api/v0/investigation/packet/render", []byte(`{}`)},
		{http.MethodPost, "/api/v0/answer-quality/score", []byte(`{}`)},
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

// TestMountReportBundleValidateRouteAndMethodIsolation proves
// MountReportBundleValidate exposes ONLY POST /api/v0/report/bundle/validate:
// GET answers 405 with Allow: POST, while sibling CLI-support routes (including
// capture), trailing slash, /readyz, and /api/v0/surface-inventory stay 404.
func TestMountReportBundleValidateRouteAndMethodIsolation(t *testing.T) {
	t.Parallel()
	mux := mountReportBundleValidateMux(t)

	getRec := serveComposeMux(t, mux, http.MethodGet, reportBundleValidateRoute, nil, eshuEnvelopeMIME)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET %s = %d; want 405; body=%s", reportBundleValidateRoute, getRec.Code, getRec.Body.String())
	}
	if allow := getRec.Header().Get("Allow"); !strings.Contains(allow, http.MethodPost) {
		t.Fatalf("GET %s Allow = %q; want POST", reportBundleValidateRoute, allow)
	}

	unmountedRoutes := []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodPost, reportBundleValidateRoute + "/", []byte(`{}`)},
		{http.MethodPost, reportBundleCaptureRoute, []byte(`{}`)},
		{http.MethodPost, serviceReportComposeRoute, []byte(`{}`)},
		{http.MethodPost, "/api/v0/investigation/packet/render", []byte(`{}`)},
		{http.MethodPost, "/api/v0/answer-quality/score", []byte(`{}`)},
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

// TestMountReportBundleBothCoexistOnSameMux proves callers can mount capture
// and validate side by side on one mux, round-trip a captured bundle into
// validate, and still keep every other CLI-support route unmounted.
func TestMountReportBundleBothCoexistOnSameMux(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	if err := coreserve.MountReportBundleCapture(mux); err != nil {
		t.Fatalf("MountReportBundleCapture(mux) = %v; want nil", err)
	}
	if err := coreserve.MountReportBundleValidate(mux); err != nil {
		t.Fatalf("MountReportBundleValidate(mux) = %v; want nil", err)
	}

	capRec := serveComposeMux(t, mux, http.MethodPost, reportBundleCaptureRoute,
		mustMarshalReportBundleJSON(t, sampleReportBundleCaptureMap()), applicationJSONMIME)
	if capRec.Code != http.StatusOK {
		t.Fatalf("capture status = %d; want 200; body=%s", capRec.Code, capRec.Body.String())
	}

	valBody := mustMarshalReportBundleJSON(t, map[string]any{
		"bundle": json.RawMessage(capRec.Body.Bytes()),
	})
	valRec := serveComposeMux(t, mux, http.MethodPost, reportBundleValidateRoute, valBody, applicationJSONMIME)
	if valRec.Code != http.StatusOK {
		t.Fatalf("validate status = %d; want 200; body=%s", valRec.Code, valRec.Body.String())
	}
	var verdict struct {
		Valid bool `json:"valid"`
	}
	if err := json.Unmarshal(valRec.Body.Bytes(), &verdict); err != nil {
		t.Fatalf("decode verdict: %v; body=%s", err, valRec.Body.String())
	}
	if !verdict.Valid {
		t.Fatalf("round-tripped bundle validated invalid: %s", valRec.Body.String())
	}

	sibling := serveComposeMux(t, mux, http.MethodPost, serviceReportComposeRoute, []byte(`{}`), eshuEnvelopeMIME)
	if sibling.Code != http.StatusNotFound {
		t.Fatalf("POST %s = %d; want 404", serviceReportComposeRoute, sibling.Code)
	}
}

// TestMountReportBundleCaptureServeContract exercises the real capture handler
// through coreserve: 200 plain JSON and envelope negotiation (plus parity
// between the two), >1 MiB accepted under the 8 MiB cap, param credential
// redaction, 422 credential-target refusal without leaking the secret, 400
// empty/malformed/missing-required/unknown-field/trailing-JSON errors, and
// >8 MiB 413 cap enforcement.
func TestMountReportBundleCaptureServeContract(t *testing.T) {
	t.Parallel()
	mux := mountReportBundleCaptureMux(t)
	validBody := mustMarshalReportBundleJSON(t, sampleReportBundleCaptureMap())

	largeAccepted := sampleReportBundleCaptureMap()
	largeAccepted["reporter_note"] = strings.Repeat("a", (1<<20)+1024)
	largeAcceptedBody := mustMarshalReportBundleJSON(t, largeAccepted)

	oversize := sampleReportBundleCaptureMap()
	oversize["reporter_note"] = strings.Repeat("n", maxReportBundleCaptureBodyBytes+1)
	oversizeBody := mustMarshalReportBundleJSON(t, oversize)

	t.Run("200_plain_and_envelope_parity", func(t *testing.T) {
		t.Parallel()

		plainEmpty := serveComposeMux(t, mux, http.MethodPost, reportBundleCaptureRoute, validBody, "")
		plainJSON := serveComposeMux(t, mux, http.MethodPost, reportBundleCaptureRoute, validBody, applicationJSONMIME)
		envRec := serveComposeMux(t, mux, http.MethodPost, reportBundleCaptureRoute, validBody, eshuEnvelopeMIME)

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

		var plainEmptyObj map[string]any
		if err := json.Unmarshal(plainEmpty.Body.Bytes(), &plainEmptyObj); err != nil {
			t.Fatalf("decode plain_empty capture: %v; body=%s", err, plainEmpty.Body.String())
		}
		if _, wrapped := plainEmptyObj["data"]; wrapped {
			t.Fatalf("plain_empty response unexpectedly carried envelope data wrapper: %s", plainEmpty.Body.String())
		}
		for _, key := range []string{"schema_version", "bundle_id", "created_at"} {
			requireNonEmptyString(t, plainEmptyObj, key)
		}

		var plainObj map[string]any
		if err := json.Unmarshal(plainJSON.Body.Bytes(), &plainObj); err != nil {
			t.Fatalf("decode plain capture: %v; body=%s", err, plainJSON.Body.String())
		}
		if _, wrapped := plainObj["data"]; wrapped {
			t.Fatalf("plain response unexpectedly carried envelope data wrapper: %s", plainJSON.Body.String())
		}
		for _, key := range []string{"schema_version", "bundle_id", "created_at"} {
			requireNonEmptyString(t, plainObj, key)
		}

		var env struct {
			Data  map[string]any `json:"data"`
			Truth map[string]any `json:"truth"`
			Error any            `json:"error"`
		}
		if err := json.Unmarshal(envRec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode envelope capture: %v; body=%s", err, envRec.Body.String())
		}
		if env.Error != nil || env.Data == nil || len(env.Truth) == 0 {
			t.Fatalf("unexpected envelope capture response: %+v; body=%s", env, envRec.Body.String())
		}
		for _, key := range []string{"schema_version", "bundle_id", "created_at"} {
			requireNonEmptyString(t, env.Data, key)
		}

		// BundleID and CreatedAt vary per capture; every other field must match
		// across empty Accept, plain JSON, and the envelope's data payload.
		delete(plainEmptyObj, "bundle_id")
		delete(plainEmptyObj, "created_at")
		delete(plainObj, "bundle_id")
		delete(plainObj, "created_at")
		delete(env.Data, "bundle_id")
		delete(env.Data, "created_at")
		if !reflect.DeepEqual(plainEmptyObj, plainObj) {
			t.Fatalf("plain_empty and plain_json capture differ:\nplain_empty=%#v\nplain_json=%#v", plainEmptyObj, plainObj)
		}
		if !reflect.DeepEqual(plainObj, env.Data) {
			t.Fatalf("plain capture and envelope data differ:\nplain=%#v\nenv=%#v", plainObj, env.Data)
		}
	})

	t.Run("200_accepts_over_1MiB_under_8MiB_cap", func(t *testing.T) {
		t.Parallel()
		rec := serveComposeMux(t, mux, http.MethodPost, reportBundleCaptureRoute, largeAcceptedBody, eshuEnvelopeMIME)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 for >1 MiB / <8 MiB capture body; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("200_redacts_param_credentials", func(t *testing.T) {
		t.Parallel()
		const secret = "s3cr3t-param-value"
		input := sampleReportBundleCaptureMap()
		input["params"] = map[string]any{"api_key": secret, "q": "auth middleware"}
		rec := serveComposeMux(t, mux, http.MethodPost, reportBundleCaptureRoute,
			mustMarshalReportBundleJSON(t, input), eshuEnvelopeMIME)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("capture response leaked planted param credential")
		}
	})

	const targetSecret = "s3cr3t-canary-value"
	credTarget := sampleReportBundleCaptureMap()
	credTarget["target"] = "https://svc:" + targetSecret + "@h.internal/tool"
	credTargetBody := mustMarshalReportBundleJSON(t, credTarget)

	missingEnvelopeData := sampleReportBundleCaptureMap()
	missingEnvelopeData["envelope"] = map[string]any{}
	missingEnvelopeBody := mustMarshalReportBundleJSON(t, missingEnvelopeData)

	unknownField := sampleReportBundleCaptureMap()
	unknownField["unknown_field"] = 1
	unknownFieldBody := mustMarshalReportBundleJSON(t, unknownField)

	errorCases := []struct {
		name         string
		body         []byte
		accept       string
		wantStatus   int
		wantDetail   string
		forbidSubstr string
	}{
		{
			name:       "empty_body_plain",
			body:       nil,
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "request body is required",
		},
		{
			name:       "empty_body_envelope",
			body:       nil,
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "request body is required",
		},
		{
			name:       "malformed_json_plain",
			body:       []byte(`{"surface":`),
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "malformed_json_envelope",
			body:       []byte(`{"surface":`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing_required_fields_plain",
			body:       []byte(`{}`),
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "surface, target, and envelope are required",
		},
		{
			name:       "missing_required_fields_envelope",
			body:       []byte(`{}`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "surface, target, and envelope are required",
		},
		{
			name:       "missing_envelope_data_and_error_envelope",
			body:       missingEnvelopeBody,
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "surface, target, and envelope are required",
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
			name:         "credential_target_refused_plain",
			body:         credTargetBody,
			accept:       applicationJSONMIME,
			wantStatus:   http.StatusUnprocessableEntity,
			forbidSubstr: targetSecret,
		},
		{
			name:         "credential_target_refused_envelope",
			body:         credTargetBody,
			accept:       eshuEnvelopeMIME,
			wantStatus:   http.StatusUnprocessableEntity,
			forbidSubstr: targetSecret,
		},
		{
			name:       "oversize_over_8MiB_plain",
			body:       oversizeBody,
			accept:     applicationJSONMIME,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "oversize_over_8MiB_envelope",
			body:       oversizeBody,
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := serveComposeMux(t, mux, http.MethodPost, reportBundleCaptureRoute, tc.body, tc.accept)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d; want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertReportBundleErrorShape(t, rec.Body.Bytes(), tc.accept, tc.wantDetail)
			if tc.forbidSubstr != "" && strings.Contains(rec.Body.String(), tc.forbidSubstr) {
				t.Fatalf("response leaked forbidden secret substring")
			}
		})
	}
}

// TestMountReportBundleValidateServeContract exercises the real validate
// handler through coreserve: 200 plain JSON and envelope negotiation for both
// valid and invalid bundles (without echoing planted credentials), 400
// empty/malformed/unknown-field/trailing-JSON errors, and >1 MiB 413 cap.
func TestMountReportBundleValidateServeContract(t *testing.T) {
	t.Parallel()
	mux := mountReportBundleValidateMux(t)
	validBundleRaw := captureSampleBundleRaw(t)

	validReqBody := mustMarshalReportBundleJSON(t, map[string]any{
		"bundle": validBundleRaw,
	})

	var tamperedBundle map[string]any
	if err := json.Unmarshal(validBundleRaw, &tamperedBundle); err != nil {
		t.Fatalf("decode valid bundle: %v", err)
	}
	queryObj, ok := tamperedBundle["query"].(map[string]any)
	if !ok {
		t.Fatalf("captured bundle missing query object: %s", validBundleRaw)
	}
	const plantedSecret = "planted-validate-secret"
	queryObj["target"] = "/api/v0/search/code?api_key=" + plantedSecret
	tamperedReqBody := mustMarshalReportBundleJSON(t, map[string]any{
		"bundle":         tamperedBundle,
		"require_public": true,
	})

	oversizeBody := mustMarshalReportBundleJSON(t, map[string]any{
		"bundle": map[string]any{
			"reporter_note": strings.Repeat("z", maxReportBundleValidateBodyBytes+1),
		},
	})

	t.Run("200_valid_plain_and_envelope_parity", func(t *testing.T) {
		t.Parallel()

		plainEmpty := serveComposeMux(t, mux, http.MethodPost, reportBundleValidateRoute, validReqBody, "")
		plainJSON := serveComposeMux(t, mux, http.MethodPost, reportBundleValidateRoute, validReqBody, applicationJSONMIME)
		envRec := serveComposeMux(t, mux, http.MethodPost, reportBundleValidateRoute, validReqBody, eshuEnvelopeMIME)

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
			t.Fatalf("decode plain_json verdict object: %v; body=%s", err, plainJSON.Body.String())
		}
		if _, wrapped := plainEmptyObj["data"]; wrapped {
			t.Fatalf("plain_empty validate response unexpectedly carried envelope data wrapper: %s", plainEmpty.Body.String())
		}
		if !reflect.DeepEqual(plainEmptyObj, plainJSONObj) {
			t.Fatalf("plain_empty and plain_json validate differ:\nplain_empty=%#v\nplain_json=%#v", plainEmptyObj, plainJSONObj)
		}

		var plain struct {
			Valid   bool   `json:"valid"`
			Message string `json:"message"`
			Data    any    `json:"data"`
		}
		if err := json.Unmarshal(plainJSON.Body.Bytes(), &plain); err != nil {
			t.Fatalf("decode plain verdict: %v; body=%s", err, plainJSON.Body.String())
		}
		if plain.Data != nil || !plain.Valid || plain.Message != "" {
			t.Fatalf("unexpected plain valid verdict: %+v; body=%s", plain, plainJSON.Body.String())
		}

		var env struct {
			Data *struct {
				Valid   bool   `json:"valid"`
				Message string `json:"message"`
			} `json:"data"`
			Error any `json:"error"`
		}
		if err := json.Unmarshal(envRec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode envelope verdict: %v; body=%s", err, envRec.Body.String())
		}
		if env.Error != nil || env.Data == nil || !env.Data.Valid || env.Data.Message != "" {
			t.Fatalf("unexpected envelope valid verdict: %+v; body=%s", env, envRec.Body.String())
		}
	})

	t.Run("200_invalid_verdict_plain_and_envelope_without_secret_leak", func(t *testing.T) {
		t.Parallel()

		plainRec := serveComposeMux(t, mux, http.MethodPost, reportBundleValidateRoute, tamperedReqBody, applicationJSONMIME)
		envRec := serveComposeMux(t, mux, http.MethodPost, reportBundleValidateRoute, tamperedReqBody, eshuEnvelopeMIME)

		if plainRec.Code != http.StatusOK {
			t.Fatalf("plain invalid status = %d; want 200; body=%s", plainRec.Code, plainRec.Body.String())
		}
		if envRec.Code != http.StatusOK {
			t.Fatalf("envelope invalid status = %d; want 200; body=%s", envRec.Code, envRec.Body.String())
		}
		if strings.Contains(plainRec.Body.String(), plantedSecret) || strings.Contains(envRec.Body.String(), plantedSecret) {
			t.Fatalf("validate response echoed planted credential")
		}

		var plain struct {
			Valid   bool   `json:"valid"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(plainRec.Body.Bytes(), &plain); err != nil {
			t.Fatalf("decode plain invalid verdict: %v", err)
		}
		if plain.Valid || plain.Message == "" {
			t.Fatalf("plain invalid verdict = %+v; want valid=false with message", plain)
		}

		var env struct {
			Data *struct {
				Valid   bool   `json:"valid"`
				Message string `json:"message"`
			} `json:"data"`
			Error any `json:"error"`
		}
		if err := json.Unmarshal(envRec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode envelope invalid verdict: %v", err)
		}
		if env.Error != nil || env.Data == nil || env.Data.Valid || env.Data.Message != plain.Message {
			t.Fatalf("envelope invalid verdict = %+v; want parity with plain %+v", env, plain)
		}
	})

	t.Run("200_empty_bundle_object_returns_invalid_verdict", func(t *testing.T) {
		t.Parallel()
		rec := serveComposeMux(t, mux, http.MethodPost, reportBundleValidateRoute, []byte(`{}`), eshuEnvelopeMIME)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data *struct {
				Valid   bool   `json:"valid"`
				Message string `json:"message"`
			} `json:"data"`
			Error any `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode envelope verdict: %v", err)
		}
		if env.Error != nil || env.Data == nil || env.Data.Valid || env.Data.Message == "" {
			t.Fatalf("empty bundle verdict = %+v; want valid=false with message", env)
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
			wantDetail: "request body is required",
		},
		{
			name:       "empty_body_envelope",
			body:       nil,
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "request body is required",
		},
		{
			name:       "malformed_json_plain",
			body:       []byte(`{"bundle":`),
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "malformed_json_envelope",
			body:       []byte(`{"bundle":`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_field_plain",
			body:       []byte(`{"bundle":{},"unknown_field":1}`),
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_field_envelope",
			body:       []byte(`{"bundle":{},"unknown_field":1}`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "trailing_json_plain",
			body:       append(append([]byte(nil), validReqBody...), " {}"...),
			accept:     applicationJSONMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "request body must hold one JSON object",
		},
		{
			name:       "trailing_json_envelope",
			body:       append(append([]byte(nil), validReqBody...), " {}"...),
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
			rec := serveComposeMux(t, mux, http.MethodPost, reportBundleValidateRoute, tc.body, tc.accept)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d; want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertReportBundleErrorShape(t, rec.Body.Bytes(), tc.accept, tc.wantDetail)
		})
	}
}
