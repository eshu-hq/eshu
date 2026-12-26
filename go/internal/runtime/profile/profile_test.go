// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package profile

import "testing"

func TestParseQueryProfile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw     string
		want    QueryProfile
		wantErr bool
	}{
		{"", "", false},
		{"local_lightweight", ProfileLocalLightweight, false},
		{"local_authoritative", ProfileLocalAuthoritative, false},
		{"local_full_stack", ProfileLocalFullStack, false},
		{"production", ProfileProduction, false},
		{"bogus", "", true},
	} {
		got, err := ParseQueryProfile(tc.raw)
		if tc.wantErr != (err != nil) || got != tc.want {
			t.Fatalf("ParseQueryProfile(%q) = (%q, %v), want (%q, wantErr=%v)", tc.raw, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestParseGraphBackend(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw     string
		want    GraphBackend
		wantErr bool
	}{
		{"", GraphBackendNeo4j, false},
		{"neo4j", GraphBackendNeo4j, false},
		{"nornicdb", "", true},
		{"nornic", "", true},
		{"NornicDB", "", true},
		{"unknown", "", true},
	} {
		got, err := ParseGraphBackend(tc.raw)
		if tc.wantErr != (err != nil) || got != tc.want {
			t.Fatalf("ParseGraphBackend(%q) = (%q, %v), want (%q, wantErr=%v)", tc.raw, got, err, tc.want, tc.wantErr)
		}
	}
}
