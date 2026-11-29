// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// TestParseIdempotencyKey pins the optional Idempotency-Key header contract
// (#11759): absent means the keyless path, and a present header must be one
// value of 1 to 255 visible ASCII bytes after trimming. A present but blank
// header is invalid, never a silent fall back to the unprotected path.
func TestParseIdempotencyKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		values      []string
		wantKey     string
		wantPresent bool
		wantErr     bool
	}{
		{name: "absent"},
		{name: "valid", values: []string{"op-2026-11-29:a"}, wantKey: "op-2026-11-29:a", wantPresent: true},
		{name: "trimmed", values: []string{"  key-1  "}, wantKey: "key-1", wantPresent: true},
		{name: "comma is one visible value", values: []string{"a,b"}, wantKey: "a,b", wantPresent: true},
		{name: "255 bytes", values: []string{strings.Repeat("k", 255)}, wantKey: strings.Repeat("k", 255), wantPresent: true},
		{name: "blank", values: []string{""}, wantPresent: true, wantErr: true},
		{name: "spaces only", values: []string{"   "}, wantPresent: true, wantErr: true},
		{name: "two values", values: []string{"a", "b"}, wantPresent: true, wantErr: true},
		{name: "256 bytes", values: []string{strings.Repeat("k", 256)}, wantPresent: true, wantErr: true},
		{name: "inner space", values: []string{"a b"}, wantPresent: true, wantErr: true},
		{name: "control byte", values: []string{"a\x01b"}, wantPresent: true, wantErr: true},
		{name: "DEL byte", values: []string{"a\x7fb"}, wantPresent: true, wantErr: true},
		{name: "non-ASCII", values: []string{"clé"}, wantPresent: true, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			header := http.Header{}
			for _, value := range tc.values {
				header.Add(idempotencyKeyHeader, value)
			}
			key, present, err := parseIdempotencyKey(header)
			if present != tc.wantPresent {
				t.Fatalf("present = %v, want %v", present, tc.wantPresent)
			}
			if tc.wantErr {
				if !errors.Is(err, errInvalidIdempotencyKey) {
					t.Fatalf("err = %v, want errInvalidIdempotencyKey", err)
				}
				return
			}
			if err != nil || key != tc.wantKey {
				t.Fatalf("key = %q, err = %v; want %q, nil", key, err, tc.wantKey)
			}
		})
	}
}

// TestKeyedFingerprintsAreDistinct proves every input that changes the
// persisted effect changes the fingerprint, the four operations never share
// a fingerprint for look-alike inputs, and values containing the separators
// the replay fingerprint joins with (comma, newline) stay unambiguous.
func TestKeyedFingerprintsAreDistinct(t *testing.T) {
	t.Parallel()
	fingerprints := map[string]string{
		"backfill scope":           backfillFingerprint(BackfillInput{ScopeID: "s"}),
		"backfill generation":      backfillFingerprint(BackfillInput{GenerationID: "s"}),
		"backfill note":            backfillFingerprint(BackfillInput{ScopeID: "s", OperatorNote: "n"}),
		"dead-letter scope":        deadLetterFingerprint(DeadLetterFilter{ScopeID: "s", Limit: 100}),
		"dead-letter limit":        deadLetterFingerprint(DeadLetterFilter{ScopeID: "s", Limit: 50}),
		"dead-letter stage":        deadLetterFingerprint(DeadLetterFilter{Stage: "s", Limit: 100}),
		"dead-letter class":        deadLetterFingerprint(DeadLetterFilter{ScopeID: "s", FailureClass: "c", Limit: 100}),
		"dead-letter note":         deadLetterFingerprint(DeadLetterFilter{ScopeID: "s", OperatorNote: "n", Limit: 100}),
		"dead-letter ids a,b":      deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"a,b"}, Limit: 100}),
		"dead-letter ids a b":      deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"a", "b"}, Limit: 100}),
		"dead-letter ids newline":  deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"a\nscope=b"}, Limit: 100}),
		"dead-letter ids space":    deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{" a"}, Limit: 100}),
		"skip repo":                skipFingerprint("s", ""),
		"skip note":                skipFingerprint("s", "n"),
		"workspace reindex":        reindexFingerprint(reindexRequest{Ingester: "repository", Scope: reindexScopeWorkspace}),
		"repository reindex s":     reindexFingerprint(reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{"s"}}),
		"repository reindex s, t":  reindexFingerprint(reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{"s", "t"}}),
		"repository reindex s,t":   reindexFingerprint(reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{"s,t"}}),
		"replay fingerprint scope": replayRequestFingerprint(nil, "s", "", "", 100, false),
	}
	seen := map[string]string{}
	for name, fingerprint := range fingerprints {
		if len(fingerprint) != 64 {
			t.Fatalf("%s fingerprint %q is not a hex sha256", name, fingerprint)
		}
		if other, dup := seen[fingerprint]; dup {
			t.Fatalf("%s and %s share fingerprint %s", name, other, fingerprint)
		}
		seen[fingerprint] = name
	}
}

// TestKeyedFingerprintsIgnoreEffectFreeDifferences proves requests with the
// same persisted effect share a fingerprint, so a same-key retry that only
// reorders ids or selectors replays instead of answering key reuse.
func TestKeyedFingerprintsIgnoreEffectFreeDifferences(t *testing.T) {
	t.Parallel()
	if deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"b", "a"}, Limit: 100}) !=
		deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"a", "b"}, Limit: 100}) {
		t.Fatal("dead-letter fingerprint depends on work_item_ids order")
	}
	a := reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{" orders", "payments", "orders "}}
	b := reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{"payments", "orders"}}
	if reindexFingerprint(a) != reindexFingerprint(b) {
		t.Fatal("repository reindex fingerprint depends on selector order, padding, or repeats")
	}
	ids := []string{"b", "a"}
	_ = deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: ids})
	if ids[0] != "b" {
		t.Fatal("dead-letter fingerprint sorted the caller's work_item_ids in place")
	}
}
