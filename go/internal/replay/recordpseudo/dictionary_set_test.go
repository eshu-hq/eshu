// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recordpseudo

import (
	"bytes"
	"testing"
)

// TestDictionarySetSkipsNoOpLearning pins the G409-annotated equality in set:
// when raw already equals its pseudonym there is nothing to learn, so the
// call stores no entry and leaves the class counter untouched. The compared
// values are plaintext recording tokens (or a public replacement label), not
// a secret digest under verification.
func TestDictionarySetSkipsNoOpLearning(t *testing.T) {
	t.Parallel()

	key, err := NewKey(bytes.Repeat([]byte("k"), MinKeyBytes))
	if err != nil {
		t.Fatalf("NewKey() error = %v, want nil", err)
	}
	d := newDictionary(key)

	d.set(ClassIdent, "w-abc", "w-abc")
	if _, ok := d.entries["w-abc"]; ok {
		t.Fatal("set(raw, raw) stored an entry, want no-op skip")
	}
	if got := d.learned[ClassIdent]; got != 0 {
		t.Fatalf("learned[ClassIdent] = %d after no-op set, want 0", got)
	}

	d.set(ClassIdent, "w-abc", "h+0123456789abcdef")
	got, ok := d.entries["w-abc"]
	if !ok {
		t.Fatal("set(raw, pseudonym) stored no entry, want one")
	}
	if got.pseudonym != "h+0123456789abcdef" {
		t.Fatalf("pseudonym = %q, want the replacement label", got.pseudonym)
	}
	if got := d.learned[ClassIdent]; got != 1 {
		t.Fatalf("learned[ClassIdent] = %d after learning one token, want 1", got)
	}
	if got := d.pseudonym("w-abc"); got != "h+0123456789abcdef" {
		t.Fatalf("pseudonym(raw) = %q, want the replacement label", got)
	}
}
