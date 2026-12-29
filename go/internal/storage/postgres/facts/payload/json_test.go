// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadstore

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

var (
	benchmarkMarshaledPayload   []byte
	benchmarkUnmarshaledPayload map[string]any
)

func TestMarshalPayloadSanitizesForPostgresJSONB(t *testing.T) {
	t.Parallel()

	t.Run("strips null unicode escapes", func(t *testing.T) {
		t.Parallel()
		payload := map[string]any{"content": "hello\u0000world"}
		data, err := MarshalPayload(payload)
		if err != nil {
			t.Fatalf("MarshalPayload() error = %v, want nil", err)
		}
		if strings.Contains(string(data), `\u0000`) {
			t.Fatalf("output contains \\u0000: %s", data)
		}
		if !strings.Contains(string(data), "hello") {
			t.Fatalf("missing content: %s", data)
		}
	})

	t.Run("preserves literal null escape source text", func(t *testing.T) {
		t.Parallel()
		const sourceText = `const delimiter = "\u0000"`
		payload := map[string]any{"content": sourceText}

		data, err := MarshalPayload(payload)
		if err != nil {
			t.Fatalf("MarshalPayload() error = %v, want nil", err)
		}

		var decoded map[string]any
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v for %s", err, data)
		}
		if got := decoded["content"]; got != sourceText {
			t.Fatalf("decoded content = %#v, want %#v", got, sourceText)
		}
	})

	t.Run("distinguishes literal escape from adjacent null byte", func(t *testing.T) {
		t.Parallel()
		const sourceText = `literal \u0000 stays`
		payload := map[string]any{"content": sourceText + "\u0000removed"}

		data, err := MarshalPayload(payload)
		if err != nil {
			t.Fatalf("MarshalPayload() error = %v, want nil", err)
		}

		var decoded map[string]any
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v for %s", err, data)
		}
		if got, want := decoded["content"], sourceText+"removed"; got != want {
			t.Fatalf("decoded content = %#v, want %#v", got, want)
		}
	})

	t.Run("strips null byte after literal backslash", func(t *testing.T) {
		t.Parallel()
		const sourcePrefix = `literal backslash \`
		payload := map[string]any{"content": sourcePrefix + "\u0000removed"}

		data, err := MarshalPayload(payload)
		if err != nil {
			t.Fatalf("MarshalPayload() error = %v, want nil", err)
		}

		var decoded map[string]any
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v for %s", err, data)
		}
		if got, want := decoded["content"], sourcePrefix+"removed"; got != want {
			t.Fatalf("decoded content = %#v, want %#v", got, want)
		}
	})

	t.Run("strips raw control bytes", func(t *testing.T) {
		t.Parallel()
		payload := map[string]any{"content": "before\x01\x02\x03after"}
		data, err := MarshalPayload(payload)
		if err != nil {
			t.Fatalf("MarshalPayload() error = %v, want nil", err)
		}
		for _, b := range data {
			if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
				t.Fatalf("output contains raw control byte 0x%02x: %s", b, data)
			}
		}
	})

	t.Run("clean payload passes through unchanged", func(t *testing.T) {
		t.Parallel()
		payload := map[string]any{"name": "eshu"}
		data, err := MarshalPayload(payload)
		if err != nil {
			t.Fatalf("MarshalPayload() error = %v, want nil", err)
		}
		if !strings.Contains(string(data), "eshu") {
			t.Fatalf("missing content: %s", data)
		}
	})

	t.Run("empty payload returns empty object", func(t *testing.T) {
		t.Parallel()
		data, err := MarshalPayload(nil)
		if err != nil {
			t.Fatalf("MarshalPayload() error = %v, want nil", err)
		}
		if string(data) != "{}" {
			t.Fatalf("got %s, want {}", data)
		}
	})
}

func TestUnmarshalFactPayloadNormalizationAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("MarshalPayload round-trip preserves exact int64 and decimals", func(t *testing.T) {
		t.Parallel()
		input := map[string]any{
			"issue_count": int64(9007199254740993),
			"neg_exact":   int64(-9007199254740993),
			"max_i64":     int64(math.MaxInt64),
			"min_i64":     int64(math.MinInt64),
			"score":       0.85,
			"nested": map[string]any{
				"count": int64(9007199254740993),
				"items": []any{int64(9007199254740993), 0.25, map[string]any{"leaf": int64(math.MinInt64)}},
			},
		}
		raw, err := MarshalPayload(input)
		if err != nil {
			t.Fatalf("MarshalPayload() error = %v", err)
		}

		decoded, err := UnmarshalFactPayload(raw)
		if err != nil {
			t.Fatalf("UnmarshalFactPayload() error = %v", err)
		}

		assertInt64 := func(name string, got any, want int64) {
			t.Helper()
			typed, ok := got.(int64)
			if !ok || typed != want {
				t.Fatalf("%s = %T(%v), want int64(%d)", name, got, got, want)
			}
		}
		assertFloat64 := func(name string, got any, want float64) {
			t.Helper()
			typed, ok := got.(float64)
			if !ok || typed != want {
				t.Fatalf("%s = %T(%v), want float64(%v)", name, got, got, want)
			}
		}

		assertInt64("issue_count", decoded["issue_count"], 9007199254740993)
		assertInt64("neg_exact", decoded["neg_exact"], -9007199254740993)
		assertInt64("max_i64", decoded["max_i64"], math.MaxInt64)
		assertInt64("min_i64", decoded["min_i64"], math.MinInt64)
		assertFloat64("score", decoded["score"], 0.85)

		nested := decoded["nested"].(map[string]any)
		assertInt64("nested.count", nested["count"], 9007199254740993)
		items := nested["items"].([]any)
		assertInt64("nested.items[0]", items[0], 9007199254740993)
		assertFloat64("nested.items[1]", items[1], 0.25)
		assertInt64("nested.items[2].leaf", items[2].(map[string]any)["leaf"], math.MinInt64)

		// Lossless JSON re-serialization and absence of json.Number.
		reencoded, err := json.Marshal(map[string]any{"issue_count": decoded["issue_count"]})
		if err != nil {
			t.Fatalf("json.Marshal() error = %v", err)
		}
		if got, want := string(reencoded), `{"issue_count":9007199254740993}`; got != want {
			t.Fatalf("json.Marshal() = %s, want %s", got, want)
		}
	})

	t.Run("grammar rules for int64 vs float64 literals", func(t *testing.T) {
		t.Parallel()
		raw := []byte(`{
			"exact_pos": 9007199254740993,
			"exact_neg": -9007199254740993,
			"max_i64": 9223372036854775807,
			"min_i64": -9223372036854775808,
			"neg_zero": -0,
			"exp_int": 7e0,
			"exp_1e18": 1e18,
			"exp_comp": 1000e-3,
			"dot_one": 1.0,
			"dot_frac": 0.85,
			"dot_exp_frac": 1.5e0,
			"dot_exp_int": 1.5e2,
			"exp_frac": 1e-1,
			"exp_frac2": 1e-2,
			"overflow_i64": 9223372036854775808,
			"underflow_i64": -9223372036854775809,
			"huge_int": 1e30,
			"matrix": [[9007199254740993, 7e0, 1.0]]
		}`)

		decoded, err := UnmarshalFactPayload(raw)
		if err != nil {
			t.Fatalf("UnmarshalFactPayload() error = %v", err)
		}

		wantInt64 := map[string]int64{
			"exact_pos": 9007199254740993,
			"exact_neg": -9007199254740993,
			"max_i64":   math.MaxInt64,
			"min_i64":   math.MinInt64,
			"neg_zero":  0,
			"exp_int":   7,
			"exp_1e18":  1000000000000000000,
			"exp_comp":  1,
		}
		for key, want := range wantInt64 {
			got, ok := decoded[key].(int64)
			if !ok || got != want {
				t.Fatalf("decoded[%q] = %T(%v), want int64(%d)", key, decoded[key], decoded[key], want)
			}
		}

		wantFloat64 := map[string]float64{
			"dot_one":       1.0,
			"dot_frac":      0.85,
			"dot_exp_frac":  1.5,
			"dot_exp_int":   150.0,
			"exp_frac":      0.1,
			"exp_frac2":     0.01,
			"overflow_i64":  9223372036854775808.0,
			"underflow_i64": -9223372036854775809.0,
			"huge_int":      1e30,
		}
		for key, want := range wantFloat64 {
			got, ok := decoded[key].(float64)
			if !ok || got != want {
				t.Fatalf("decoded[%q] = %T(%v), want float64(%v)", key, decoded[key], decoded[key], want)
			}
		}

		row := decoded["matrix"].([]any)[0].([]any)
		if got, ok := row[0].(int64); !ok || got != 9007199254740993 {
			t.Fatalf("matrix[0][0] = %T(%v), want int64(9007199254740993)", row[0], row[0])
		}
		if got, ok := row[1].(int64); !ok || got != 7 {
			t.Fatalf("matrix[0][1] = %T(%v), want int64(7)", row[1], row[1])
		}
		if got, ok := row[2].(float64); !ok || got != 1.0 {
			t.Fatalf("matrix[0][2] = %T(%v), want float64(1.0)", row[2], row[2])
		}
	})

	t.Run("legacy empty null and empty object return nil without error", func(t *testing.T) {
		t.Parallel()
		for _, raw := range [][]byte{nil, {}, []byte("{}"), []byte(" {} \n"), []byte("null"), []byte(" null\t")} {
			got, err := UnmarshalFactPayload(raw)
			if err != nil {
				t.Fatalf("UnmarshalFactPayload(%q) error = %v, want nil", raw, err)
			}
			if got != nil {
				t.Fatalf("UnmarshalFactPayload(%q) = %#v, want nil", raw, got)
			}
		}
	})

	t.Run("malformed trailing non-object and out-of-range fail closed without echoing raw bytes", func(t *testing.T) {
		t.Parallel()
		const secret = "SECRET_TOKEN_DO_NOT_LEAK_987654"
		invalidCases := []struct {
			name    string
			raw     []byte
			wantErr error
		}{
			{name: "whitespace only", raw: []byte("   "), wantErr: ErrInvalidFactPayload},
			{name: "malformed syntax with secret", raw: []byte(`{"token":"` + secret + `",`), wantErr: ErrInvalidFactPayload},
			{name: "trailing object", raw: []byte(`{"token":"` + secret + `"} {"extra":1}`), wantErr: ErrInvalidFactPayload},
			{name: "trailing garbage", raw: []byte(`{} ` + secret), wantErr: ErrInvalidFactPayload},
			{name: "null trailing token", raw: []byte(`null 123`), wantErr: ErrInvalidFactPayload},
			{name: "array non-object", raw: []byte(`["` + secret + `"]`), wantErr: ErrInvalidFactPayload},
			{name: "scalar string", raw: []byte(`"` + secret + `"`), wantErr: ErrInvalidFactPayload},
			{name: "scalar number", raw: []byte(`42`), wantErr: ErrInvalidFactPayload},
			{name: "scalar bool", raw: []byte(`true`), wantErr: ErrInvalidFactPayload},
			{name: "NaN literal", raw: []byte(`{"x":NaN,"token":"` + secret + `"}`), wantErr: ErrInvalidFactPayload},
			{name: "Inf literal", raw: []byte(`{"x":Infinity,"token":"` + secret + `"}`), wantErr: ErrInvalidFactPayload},
			{name: "float64 overflow 1e309", raw: []byte(`{"x":1e309,"token":"` + secret + `"}`), wantErr: ErrFactPayloadNumberOutOfRange},
			{name: "float64 negative overflow", raw: []byte(`{"x":-1e309,"token":"` + secret + `"}`), wantErr: ErrFactPayloadNumberOutOfRange},
			{name: "nested slice overflow", raw: []byte(`{"items":[1,[1e309]],"token":"` + secret + `"}`), wantErr: ErrFactPayloadNumberOutOfRange},
			{name: "huge digit string overflow", raw: []byte(`{"x":` + strings.Repeat("9", 400) + `,"token":"` + secret + `"}`), wantErr: ErrFactPayloadNumberOutOfRange},
		}

		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got, err := UnmarshalFactPayload(tc.raw)
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("UnmarshalFactPayload(%s) error = %v, want %v", tc.name, err, tc.wantErr)
				}
				if got != nil {
					t.Fatalf("UnmarshalFactPayload(%s) payload = %#v, want nil", tc.name, got)
				}
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaked raw payload secret: %q", err.Error())
				}
				if len(err.Error()) > 128 {
					t.Fatalf("error message not bounded (len=%d): %q", len(err.Error()), err.Error())
				}
			})
		}
	})

	t.Run("UnmarshalPayload keeps legacy float64 contract for queue and scope metadata", func(t *testing.T) {
		t.Parallel()
		got, err := UnmarshalPayload([]byte(`{"attempt":7}`))
		if err != nil {
			t.Fatalf("UnmarshalPayload() error = %v", err)
		}
		if _, ok := got["attempt"].(float64); !ok {
			t.Fatalf("UnmarshalPayload()[attempt] = %T, want float64", got["attempt"])
		}
	})
}

func BenchmarkMarshalPayloadSourceText(b *testing.B) {
	testCases := map[string]string{
		"clean":        strings.Repeat("const delimiter = colon\n", 256),
		"literal_null": strings.Repeat(`const delimiter = "\u0000"`+"\n", 256),
	}
	for name, sourceText := range testCases {
		b.Run(name, func(b *testing.B) {
			payload := map[string]any{"content": sourceText}
			b.ReportAllocs()
			for b.Loop() {
				data, err := MarshalPayload(payload)
				if err != nil {
					b.Fatal(err)
				}
				benchmarkMarshaledPayload = data
			}
		})
	}
}

func benchmarkUnmarshalPayloads() map[string][]byte {
	return map[string][]byte{
		"work_item_metadata": []byte(`{"provider":"jira_cloud","project_id":"10042","project_key":"ENG","issue_count":9007199254740993,"visibility_state":"visible","redaction_policy_version":"1.0.0"}`),
		"entity_numeric":     []byte(`{"repo_id":"repo-1","relative_path":"internal/service/handler.go","entity_type":"Function","entity_name":"ServeHTTP","start_line":42,"end_line":118,"start_byte":1024,"end_byte":4096,"language":"go","metadata":{"cyclomatic_complexity":7,"confidence":0.95,"lines":[42,43,44,45]}}`),
		"strings_heavy":      []byte(`{"repo_id":"repo-1","relative_path":"internal/service/handler.go","content_digest":"sha256:abcdef0123456789","language":"go","source_cache":"func ServeHTTP(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }"}`),
	}
}

func BenchmarkUnmarshalPayload(b *testing.B) {
	for name, raw := range benchmarkUnmarshalPayloads() {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				decoded, err := UnmarshalPayload(raw)
				if err != nil {
					b.Fatal(err)
				}
				benchmarkUnmarshaledPayload = decoded
			}
		})
	}
}

func BenchmarkUnmarshalFactPayload(b *testing.B) {
	for name, raw := range benchmarkUnmarshalPayloads() {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				decoded, err := UnmarshalFactPayload(raw)
				if err != nil {
					b.Fatal(err)
				}
				benchmarkUnmarshaledPayload = decoded
			}
		})
	}
}

func TestDecodeTypedFilePayloadFastAndFallback(t *testing.T) {
	t.Parallel()

	t.Run("fast path decodes clean shape", func(t *testing.T) {
		t.Parallel()
		typed, err := DecodeTypedFilePayload([]byte(`{"repo_id":"r1","parsed_file_data":{"language":"go"}}`))
		if err != nil {
			t.Fatalf("DecodeTypedFilePayload() error = %v, want nil", err)
		}
		if typed.RepoID != "r1" {
			t.Fatalf("RepoID = %q, want %q", typed.RepoID, "r1")
		}
		if typed.Parsed == nil || typed.Parsed.Language != "go" {
			t.Fatalf("Parsed.Language = %+v, want go", typed.Parsed)
		}
	})

	t.Run("hostile number shape falls back to map decode", func(t *testing.T) {
		t.Parallel()
		typed, err := DecodeTypedFilePayload([]byte(`{"repo_id":42,"parsed_file_data":{"language":"go"}}`))
		if err != nil {
			t.Fatalf("DecodeTypedFilePayload() error = %v, want nil (shape mismatch must not fail)", err)
		}
		if typed.RepoID != "42" {
			t.Fatalf("RepoID = %q, want %q (tolerant map fallback)", typed.RepoID, "42")
		}
	})

	t.Run("malformed JSON errors", func(t *testing.T) {
		t.Parallel()
		if _, err := DecodeTypedFilePayload([]byte(`{invalid`)); err == nil {
			t.Fatal("DecodeTypedFilePayload() error = nil, want non-nil for malformed JSON")
		}
	})

	t.Run("projected envelope carries file kind and ids", func(t *testing.T) {
		t.Parallel()
		typed, err := DecodeTypedFilePayload([]byte(`{"repo_id":"r1"}`))
		if err != nil {
			t.Fatalf("DecodeTypedFilePayload() error = %v, want nil", err)
		}
		env := ProjectTypedFileEnvelope(typed, "fact-1", "scope-1", true)
		if env.FactID != "fact-1" || env.ScopeID != "scope-1" || !env.IsTombstone {
			t.Fatalf("envelope ids = %+v, want fact-1/scope-1/tombstone", env)
		}
		if env.FactKind != "file" {
			t.Fatalf("FactKind = %q, want %q", env.FactKind, "file")
		}
		if env.Payload["repo_id"] != "r1" {
			t.Fatalf("projected repo_id = %v, want r1: %+v", env.Payload["repo_id"], env.Payload)
		}
	})
}

func TestDecodeTypedFileEnvelopeSeam(t *testing.T) {
	t.Parallel()

	t.Run("malformed JSON fails closed", func(t *testing.T) {
		t.Parallel()
		if _, err := DecodeTypedFileEnvelope([]byte(`{invalid`), "f1", "s1", false); err == nil {
			t.Fatal("DecodeTypedFileEnvelope() error = nil, want non-nil for malformed JSON")
		}
	})

	t.Run("clean shape projects the trimmed envelope", func(t *testing.T) {
		t.Parallel()
		env, err := DecodeTypedFileEnvelope([]byte(`{"repo_id":"r9"}`), "f9", "s9", true)
		if err != nil {
			t.Fatalf("DecodeTypedFileEnvelope() error = %v, want nil", err)
		}
		if env.FactID != "f9" || env.ScopeID != "s9" || !env.IsTombstone || env.FactKind != "file" {
			t.Fatalf("envelope = %+v, want f9/s9/tombstone/file", env)
		}
		if env.Payload["repo_id"] != "r9" {
			t.Fatalf("projected repo_id = %v, want r9", env.Payload["repo_id"])
		}
	})
}
