// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

import "testing"

func TestRootsWithCopiesWithoutMutatingBase(t *testing.T) {
	t.Parallel()

	base := roots{"fact": {}}
	extended := base.with("item", "other")
	if _, leaked := base["item"]; leaked {
		t.Fatal("base.with mutated caller roots map with \"item\"")
	}
	if _, ok := extended["fact"]; !ok {
		t.Fatal("extended roots lost base key \"fact\"")
	}
	if _, ok := extended["item"]; !ok {
		t.Fatal("extended roots missing added key \"item\"")
	}
	if _, ok := extended["other"]; !ok {
		t.Fatal("extended roots missing added key \"other\"")
	}
	base["later"] = struct{}{}
	if _, aliased := extended["later"]; aliased {
		t.Fatal("extended roots aliased base map after base mutation")
	}
}
