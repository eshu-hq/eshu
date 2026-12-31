// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"testing"

	screach "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// The supply-chain impact handler decides scope-file delegation and the paged
// Python fold with run-time type assertions against the production fact store.
// Go satisfies those interfaces by identical method signature, so a drifted
// signature compiles everywhere and silently turns the delegation off (#13722:
// FactStore took contractsupply.FileFoldSnapshot while the interface still
// named *FileReachabilityFold). These assertions pin the store to the seams
// core.scopeFactKindsForLoad requires at compile time.
var (
	_ screach.PythonReachabilityFileFolder    = postgres.FactStore{}
	_ screach.ActiveJVMReachabilityFactLoader = postgres.FactStore{}
)

// TestFactStoreSatisfiesScopeFileDelegationSeams keeps the compile-time
// assertions above attached to a named test so a package listing shows the
// guard exists.
func TestFactStoreSatisfiesScopeFileDelegationSeams(t *testing.T) {
	t.Parallel()
	var store any = postgres.FactStore{}
	if _, ok := store.(screach.PythonReachabilityFileFolder); !ok {
		t.Fatal("postgres.FactStore does not satisfy reach.PythonReachabilityFileFolder; scope-file delegation would silently stay off")
	}
	if _, ok := store.(screach.ActiveJVMReachabilityFactLoader); !ok {
		t.Fatal("postgres.FactStore does not satisfy reach.ActiveJVMReachabilityFactLoader; scope-file delegation would silently stay off")
	}
}
