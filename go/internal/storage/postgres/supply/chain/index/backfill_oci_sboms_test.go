// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestIsOCIBackfillScopeSpellings pins every historical OCI scope-ID
// spelling: each prefix matches only through its own disjunct, so dropping
// any of them (or collapsing the disjunction) flips its row.
func TestIsOCIBackfillScopeSpellings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		scope string
		want  bool
	}{
		{"underscore prefix hits", "oci_registry/r1", true},
		{"dash prefix hits", "oci-registry/r1", true},
		{"scheme prefix hits", "oci://r1", true},
		{"surrounding whitespace is trimmed", "  oci_registry/r1  ", true},
		{"empty misses", "", false},
		{"unrelated scope misses", "other:x", false},
		{"near-prefix misses", "oci_x/r1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isOCIBackfillScope(tc.scope); got != tc.want {
				t.Fatalf("isOCIBackfillScope(%q) = %v, want %v", tc.scope, got, tc.want)
			}
		})
	}
}

// TestLoadOCIAttachedSBOMEnvelopesBranches pins the early exits of the
// attached-SBOM load: no digests means no query, a docIDs failure propagates,
// and zero docIDs stop before the envelope query.
func TestLoadOCIAttachedSBOMEnvelopesBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ociEnv := func(payload map[string]any) facts.Envelope {
		return facts.Envelope{FactID: "oci", Payload: payload}
	}

	t.Run("no digest keys loads nothing without querying", func(t *testing.T) {
		t.Parallel()
		stub := &stubDB{sets: map[string][]stubRowSet{}}
		envs, err := loadOCIAttachedSBOMEnvelopes(ctx, stub, []facts.Envelope{ociEnv(map[string]any{"other": "x"}), ociEnv(nil)})
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if envs != nil {
			t.Fatalf("envs = %+v, want nil", envs)
		}
		if queried(t, stub.queryLog, loadAttachedDocumentIDsByDigestSQL) {
			t.Fatalf("docIDs query issued = true, want false: %v", stub.queryLog)
		}
	})

	t.Run("empty digest value is skipped", func(t *testing.T) {
		t.Parallel()
		stub := &stubDB{sets: map[string][]stubRowSet{}}
		envs, err := loadOCIAttachedSBOMEnvelopes(ctx, stub, []facts.Envelope{ociEnv(map[string]any{"digest": ""})})
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if envs != nil {
			t.Fatalf("envs = %+v, want nil", envs)
		}
		if queried(t, stub.queryLog, loadAttachedDocumentIDsByDigestSQL) {
			t.Fatalf("docIDs query issued = true, want false: %v", stub.queryLog)
		}
	})

	t.Run("digest present issues the docIDs query", func(t *testing.T) {
		t.Parallel()
		stub := &stubDB{sets: map[string][]stubRowSet{loadAttachedDocumentIDsByDigestSQL: rowSets()}}
		envs, err := loadOCIAttachedSBOMEnvelopes(ctx, stub, []facts.Envelope{ociEnv(map[string]any{"digest": "sha256:abc"})})
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if envs != nil {
			t.Fatalf("envs = %+v, want nil for zero docIDs", envs)
		}
		if !queried(t, stub.queryLog, loadAttachedDocumentIDsByDigestSQL) {
			t.Fatal("docIDs query issued = false, want true")
		}
	})

	t.Run("docIDs query error propagates", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("boom")
		stub := &stubDB{sets: map[string][]stubRowSet{
			loadAttachedDocumentIDsByDigestSQL: {{err: sentinel}},
		}}
		_, err := loadOCIAttachedSBOMEnvelopes(ctx, stub, []facts.Envelope{ociEnv(map[string]any{"resolved_digest": "sha256:abc"})})
		if !errors.Is(err, sentinel) {
			t.Fatalf("error = %v, want the docIDs sentinel", err)
		}
	})

	t.Run("zero docIDs stop before the envelope query", func(t *testing.T) {
		t.Parallel()
		stub := &stubDB{sets: map[string][]stubRowSet{loadAttachedDocumentIDsByDigestSQL: rowSets()}}
		envs, err := loadOCIAttachedSBOMEnvelopes(ctx, stub, []facts.Envelope{ociEnv(map[string]any{"subject_digest": "sha256:abc"})})
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if envs != nil {
			t.Fatalf("envs = %+v, want nil", envs)
		}
		if queried(t, stub.queryLog, loadActiveSBOMComponentsByDocSQL) {
			t.Fatalf("envelope query issued = true, want false: %v", stub.queryLog)
		}
	})
}
