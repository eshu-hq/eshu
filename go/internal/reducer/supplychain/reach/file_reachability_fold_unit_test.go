// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"reflect"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

type foldSnapshotStub struct{}

func (foldSnapshotStub) Clone() contractsupply.FileFoldSnapshot { return foldSnapshotStub{} }

func (foldSnapshotStub) ReplaceFrom(contractsupply.FileFoldSnapshot) {}

func fileEnvelopeForFold(factID string) facts.Envelope {
	return facts.Envelope{FactID: factID, FactKind: factload.FactKindFile}
}

func TestReplaceFromGuards(t *testing.T) {
	t.Parallel()

	t.Run("nil receiver does not panic", func(t *testing.T) {
		t.Parallel()
		var f *FileReachabilityFold
		f.ReplaceFrom(NewFileReachabilityFold(nil))
		if f != nil {
			t.Fatal("nil receiver must stay nil")
		}
	})

	t.Run("nil other leaves fold unchanged", func(t *testing.T) {
		t.Parallel()
		f := NewFileReachabilityFold([]facts.Envelope{fileEnvelopeForFold("f1")})
		f.ReplaceFrom(nil)
		if !reflect.DeepEqual(mapKeys(f.Seen), []string{"f1"}) {
			t.Fatalf("Seen = %v, want [f1]", mapKeys(f.Seen))
		}
	})

	t.Run("foreign snapshot leaves fold unchanged", func(t *testing.T) {
		t.Parallel()
		f := NewFileReachabilityFold([]facts.Envelope{fileEnvelopeForFold("f1")})
		f.ReplaceFrom(foldSnapshotStub{})
		if !reflect.DeepEqual(mapKeys(f.Seen), []string{"f1"}) {
			t.Fatalf("Seen = %v, want [f1]", mapKeys(f.Seen))
		}
		if f.Files() != 0 {
			t.Fatalf("Files() = %d, want 0 (constructor only seeds Seen)", f.Files())
		}
	})

	t.Run("typed-nil snapshot leaves fold unchanged", func(t *testing.T) {
		t.Parallel()
		f := NewFileReachabilityFold([]facts.Envelope{fileEnvelopeForFold("f1")})
		var nilFold *FileReachabilityFold
		f.ReplaceFrom(nilFold)
		if !reflect.DeepEqual(mapKeys(f.Seen), []string{"f1"}) {
			t.Fatalf("Seen = %v, want [f1]", mapKeys(f.Seen))
		}
	})

	t.Run("same-type snapshot replaces state", func(t *testing.T) {
		t.Parallel()
		a := NewFileReachabilityFold([]facts.Envelope{fileEnvelopeForFold("f1")})
		b := NewFileReachabilityFold([]facts.Envelope{fileEnvelopeForFold("f2")})
		a.ReplaceFrom(b)
		if !reflect.DeepEqual(mapKeys(a.Seen), []string{"f2"}) {
			t.Fatalf("Seen = %v, want [f2]", mapKeys(a.Seen))
		}
	})
}

func TestFileReachabilityDigestFactKindMatchesContract(t *testing.T) {
	t.Parallel()
	if FileReachabilityDigestFactKind != contractsupply.FactKindFileReachabilityDigest {
		t.Fatalf("FileReachabilityDigestFactKind = %q, want %q", FileReachabilityDigestFactKind, contractsupply.FactKindFileReachabilityDigest)
	}
}

func mapKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}
