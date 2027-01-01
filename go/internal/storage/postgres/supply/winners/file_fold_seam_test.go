// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	screach "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
)

// The supply-chain impact handler decides scope-file delegation and the paged
// Python fold with run-time type assertions against the production fact store.
// Go satisfies those interfaces by identical method signature, so a drifted
// signature compiles everywhere and silently turns the delegation off (#13722:
// FactStore took contractsupply.FileFoldSnapshot while the interface still
// named *FileReachabilityFold). These assertions pin the store to the seams
// core.scopeFactKindsForLoad requires at compile time.
var (
	_ screach.PythonReachabilityFileFolder    = factstore.FactStore{}
	_ screach.ActiveJVMReachabilityFactLoader = factstore.FactStore{}
)

// TestFactStoreSatisfiesScopeFileDelegationSeams keeps the compile-time
// assertions above attached to a named test so a package listing shows the
// guard exists.
func TestFactStoreSatisfiesScopeFileDelegationSeams(t *testing.T) {
	t.Parallel()
	var store any = factstore.FactStore{}
	if _, ok := store.(screach.PythonReachabilityFileFolder); !ok {
		t.Fatal("factstore.FactStore does not satisfy reach.PythonReachabilityFileFolder; scope-file delegation would silently stay off")
	}
	if _, ok := store.(screach.ActiveJVMReachabilityFactLoader); !ok {
		t.Fatal("factstore.FactStore does not satisfy reach.ActiveJVMReachabilityFactLoader; scope-file delegation would silently stay off")
	}
}
