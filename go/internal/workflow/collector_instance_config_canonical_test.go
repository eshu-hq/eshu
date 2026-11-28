// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflow

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// canonicalCorpusRow is one row of testdata/canonical_configuration_corpus.json.
// Stored is the text PostgreSQL 18.6 returned for the raw document cast to
// jsonb and back to text.
type canonicalCorpusRow struct {
	Name                          string `json:"name"`
	Raw                           string `json:"raw"`
	Canonical                     string `json:"canonical"`
	Stored                        string `json:"stored"`
	NumberLiteralsRewrittenByJSON bool   `json:"number_literals_rewritten_by_jsonb"`
}

func loadCanonicalCorpus(t *testing.T) []canonicalCorpusRow {
	t.Helper()
	data, err := os.ReadFile("testdata/canonical_configuration_corpus.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var doc struct {
		Rows []canonicalCorpusRow `json:"rows"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode corpus: %v", err)
	}
	if len(doc.Rows) == 0 {
		t.Fatal("corpus has no rows")
	}
	return doc.Rows
}

// decodeAnyLastWins decodes text with encoding/json semantics into a generic
// value, the shape every in-tree decoder sees.
func decodeAnyLastWins(t *testing.T, text string) any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode %q: %v", text, err)
	}
	return value
}

func TestCanonicalCollectorConfigurationCorpus(t *testing.T) {
	t.Parallel()

	for _, row := range loadCanonicalCorpus(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			got, _, err := CanonicalCollectorConfiguration(row.Raw)
			if err != nil {
				t.Fatalf("CanonicalCollectorConfiguration() error = %v", err)
			}
			if got != row.Canonical {
				t.Fatalf("canonical = %s, want %s", got, row.Canonical)
			}
			again, dups, err := CanonicalCollectorConfiguration(got)
			if err != nil || again != got || dups != 0 {
				t.Fatalf("second pass = (%s, %d, %v), want (%s, 0, nil): not idempotent", again, dups, err, got)
			}
			// Without exponent literals the decoded document equals what
			// PostgreSQL stores, so every decoder reads one value.
			if !row.NumberLiteralsRewrittenByJSON {
				if got, want := decodeAnyLastWins(t, row.Canonical), decodeAnyLastWins(t, row.Stored); !reflect.DeepEqual(got, want) {
					t.Fatalf("canonical decodes to %#v, stored decodes to %#v", got, want)
				}
			}
		})
	}
}

func TestCanonicalCollectorConfiguration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		raw       string
		want      string
		wantDups  int
		wantError bool
	}{
		{name: "blank", raw: "", want: "{}"},
		{name: "whitespace only", raw: " \n\t ", want: "{}"},
		{name: "length then bytes", raw: `{"bb":1,"a":2,"B":3,"aa":4}`, want: `{"B":3,"a":2,"aa":4,"bb":1}`},
		{name: "last duplicate wins whole", raw: `{"a":{"x":1},"a":{"y":2}}`, want: `{"a":{"y":2}}`, wantDups: 1},
		{name: "three duplicates", raw: `{"a":1,"a":2,"a":3}`, want: `{"a":3}`, wantDups: 2},
		{name: "escaped equal keys", raw: `{"a":1,"\u0061":2}`, want: `{"a":2}`, wantDups: 1},
		{name: "nested and array duplicates", raw: `{"t":[{"x":1,"x":2}],"u":{"y":1,"y":2}}`, want: `{"t":[{"x":2}],"u":{"y":2}}`, wantDups: 2},
		{name: "array order kept", raw: `{"a":[3,1,2]}`, want: `{"a":[3,1,2]}`},
		{name: "scalars verbatim", raw: `{"n":1e2,"s":"A","f":1.50}`, want: `{"f":1.50,"n":1e2,"s":"A"}`},
		{name: "html characters not escaped", raw: `{"<&>":1}`, want: `{"<&>":1}`},
		{name: "compact", raw: "{ \"a\" : [ 1 , 2 ] }", want: `{"a":[1,2]}`},
		{name: "top level null", raw: "null", want: "null"},
		{name: "invalid json", raw: `{"a":`, wantError: true},
		{name: "trailing data", raw: `{} {}`, wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, dups, err := CanonicalCollectorConfiguration(tt.raw)
			if tt.wantError {
				if err == nil {
					t.Fatalf("CanonicalCollectorConfiguration(%q) = %q, want an error", tt.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("CanonicalCollectorConfiguration(%q) error = %v", tt.raw, err)
			}
			if got != tt.want || dups != tt.wantDups {
				t.Fatalf("CanonicalCollectorConfiguration(%q) = (%s, %d), want (%s, %d)", tt.raw, got, dups, tt.want, tt.wantDups)
			}
			if !bytes.Equal([]byte(got), bytes.TrimSpace([]byte(got))) {
				t.Fatalf("canonical %q has surrounding whitespace", got)
			}
		})
	}
}
