// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"slices"
	"testing"
)

func TestLiveFamiliesIncludesCloud(t *testing.T) {
	t.Parallel()

	var found *liveFamily
	for _, fam := range liveFamilies() {
		if fam.name == "cloud" {
			f := fam
			found = &f
			break
		}
	}
	if found == nil {
		t.Fatal("liveFamilies() missing cloud family")
	}
	want := []string{
		"cloud.resource",
		"cloud.relationship",
		"cloud.dns_record",
		"cloud.tag_observation",
		"cloud.warning",
	}
	kinds := found.kinds()
	if !slices.Equal(kinds, want) {
		t.Fatalf("cloud kinds = %v, want %v", kinds, want)
	}
	for _, kind := range want {
		ver, ok := found.version(kind)
		if !ok || ver != "1.0.0" {
			t.Fatalf("schemaVersion(%q) = (%q, %v), want (\"1.0.0\", true)", kind, ver, ok)
		}
	}
	if ver, ok := found.version("cloud.nonexistent"); ok || ver != "" {
		t.Fatalf("schemaVersion(unknown) = (%q, %v), want (\"\", false)", ver, ok)
	}
}

func TestLiveFamiliesIncludesCodeDataflow(t *testing.T) {
	t.Parallel()

	var found *liveFamily
	for _, fam := range liveFamilies() {
		if fam.name == "code_dataflow" {
			f := fam
			found = &f
			break
		}
	}
	if found == nil {
		t.Fatal("liveFamilies() missing code_dataflow family")
	}
	want := []string{
		"code_dataflow_scanned",
		"code_dataflow_function",
		"code_taint_evidence",
		"code_interproc_evidence",
		"code_function_summary",
		"code_function_source",
	}
	kinds := found.kinds()
	if !slices.Equal(kinds, want) {
		t.Fatalf("code_dataflow kinds = %v, want %v", kinds, want)
	}
	for _, kind := range want {
		ver, ok := found.version(kind)
		if !ok || ver != "1.0.0" {
			t.Fatalf("schemaVersion(%q) = (%q, %v), want (\"1.0.0\", true)", kind, ver, ok)
		}
	}
	if ver, ok := found.version("code_dataflow_nonexistent"); ok || ver != "" {
		t.Fatalf("schemaVersion(unknown) = (%q, %v), want (\"\", false)", ver, ok)
	}
}
