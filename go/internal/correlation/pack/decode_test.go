// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"gopkg.in/yaml.v3"
)

func readPilot(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/aws/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// yamlToJSON re-encodes a YAML document as JSON with reordered, shuffled-by-map
// keys, giving a byte-different document for the same pack.
func yamlToJSON(t *testing.T, data []byte) []byte {
	t.Helper()
	var generic any
	if err := yaml.Unmarshal(data, &generic); err != nil {
		t.Fatal(err)
	}
	out, err := json.MarshalIndent(generic, "", "\t") // encoding/json sorts map keys alphabetically
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDigestIsStableAcrossEncodingAndDefaults(t *testing.T) {
	t.Parallel()

	yamlDoc := readPilot(t, "ec2_uses_profile")
	fromYAML, err := pack.Decode(yamlDoc)
	if err != nil {
		t.Fatal(err)
	}
	fromJSON, err := pack.Decode(yamlToJSON(t, yamlDoc))
	if err != nil {
		t.Fatalf("Decode(json) error = %v", err)
	}
	want, err := fromYAML.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(want, pack.DigestPrefix) || len(want) != len(pack.DigestPrefix)+64 {
		t.Fatalf("Digest() = %q, want sha256:<64 hex>", want)
	}
	if got, _ := fromJSON.Digest(); got != want {
		t.Fatalf("json digest = %s, want yaml digest %s", got, want)
	}

	// An omitted default and the same default spelled out are the same pack.
	stripped := fromYAML
	stripped.TiePolicy, stripped.TruthCeiling = "", ""
	if got, _ := stripped.Digest(); got != want {
		t.Fatalf("digest with defaults omitted = %s, want %s", got, want)
	}

	// Any real change must move the digest.
	changed := fromYAML
	changed.Metadata.Version = "1.0.1"
	if got, _ := changed.Digest(); got == want {
		t.Fatal("digest did not change when metadata.version changed")
	}
}

func TestDecodeIsStrict(t *testing.T) {
	t.Parallel()

	valid := string(readPilot(t, "s3_logs_to"))
	tests := []struct {
		name string
		doc  string
	}{
		{"empty", "  \n"},
		{"unknown top-level yaml field", valid + "\nsurprise: true\n"},
		{"unknown nested yaml field", strings.Replace(valid, "owner: eshu-core", "owner: eshu-core\n  nickname: x", 1)},
		{"duplicate yaml key", strings.Replace(valid, "tie_policy: abstain_ambiguous", "tie_policy: abstain_ambiguous\ntie_policy: abstain_on_conflict", 1)},
		{"second yaml document", valid + "\n---\n" + valid},
		{"unknown json field", `{"api_version":"correlation-pack/v1","bogus":1}`},
		{"duplicate json key", `{"api_version":"correlation-pack/v1","api_version":"correlation-pack/v2"}`},
		{"trailing json data", string(yamlToJSON(t, []byte(valid))) + `{}`},
		{"wrong api version", strings.Replace(valid, "correlation-pack/v1", "correlation-pack/v2", 1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := pack.Decode([]byte(tc.doc))
			if err == nil {
				t.Fatal("Decode() error = nil, want non-nil")
			}
			if !errors.Is(err, pack.ErrDecode) {
				t.Fatalf("Decode() error = %v, want errors.Is ErrDecode", err)
			}
		})
	}
}
