// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"crypto/sha256"
	"testing"
)

// TestWriteStringMapEmitsKeysInSortedOrder pins the Wave 2 migration of
// writeStringMap from the hand-rolled sortedKeys helper to
// slices.Sorted(maps.Keys(...)): hashing the same entries must produce the
// identical digest as writing the entries in ascending key order, and the
// digest must be stable across repeated runs despite Go map iteration order.
func TestWriteStringMapEmitsKeysInSortedOrder(t *testing.T) {
	t.Parallel()

	m := map[string]string{"zebra": "1", "apple": "2", "mango": "3"}

	want := &keyHasher{h: sha256.New()}
	for _, key := range []string{"apple", "mango", "zebra"} {
		want.writeStr("imap:"+key, m[key])
	}
	wantDigest := want.h.Sum(nil)

	for i := 0; i < 25; i++ {
		got := &keyHasher{h: sha256.New()}
		got.writeStringMap("imap", m)
		if !bytes.Equal(got.h.Sum(nil), wantDigest) {
			t.Fatalf("run %d: writeStringMap digest differs from sorted-order digest", i)
		}
	}
}

// TestWriteStringMapEmptyMapWritesNothing pins the empty-map behavior of the
// migrated call: no keys means no hash writes, so the digest matches a hasher
// that wrote nothing.
func TestWriteStringMapEmptyMapWritesNothing(t *testing.T) {
	t.Parallel()

	got := &keyHasher{h: sha256.New()}
	got.writeStringMap("imap", map[string]string{})

	want := &keyHasher{h: sha256.New()}

	if !bytes.Equal(got.h.Sum(nil), want.h.Sum(nil)) {
		t.Fatal("writeStringMap with an empty map must not write to the hash")
	}
}
