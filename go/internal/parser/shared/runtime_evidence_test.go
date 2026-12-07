// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import "testing"

func TestRuntimeEvidenceAddWithDistribution(t *testing.T) {
	t.Parallel()

	ev := NewRuntimeEvidence([]byte("corretto_version: 17.0.10\n"))
	ev.AddWithDistribution("ansible_var_runtime", "java", "17.0.10", "corretto", 1)
	ev.AddWithDistribution("ansible_var_runtime", "java", "11.0.22", "bad://dist", 2)

	if len(ev.Values) != 2 {
		t.Fatalf("len(Values) = %d, want 2", len(ev.Values))
	}
	if got, want := ev.Values[0].Distribution, "corretto"; got != want {
		t.Fatalf("Values[0].Distribution = %q, want %q", got, want)
	}
	if got := ev.Values[1].Distribution; got != "" {
		t.Fatalf("Values[1].Distribution = %q, want empty for unsafe token", got)
	}
}

func TestRuntimeEvidenceBindOriginal(t *testing.T) {
	t.Parallel()

	normalized := []byte("corretto_version: 17.0.10\n")
	original := []byte("corretto_version: 17.0.10\r\n")
	ev := NewRuntimeEvidence(normalized)
	ev.Add("ansible_var_runtime", "java", "17.0.10", 1)
	ev.BindOriginal(original)

	if ev.Digest != RuntimeDigest(original) {
		t.Fatalf("Digest = %q, want %q", ev.Digest, RuntimeDigest(original))
	}
	if ev.ByteSize != len(original) {
		t.Fatalf("ByteSize = %d, want %d", ev.ByteSize, len(original))
	}
	if len(ev.Values) != 1 || ev.State != "parsed_values" {
		t.Fatalf("unexpected Values/State after BindOriginal: %+v", ev)
	}
}
