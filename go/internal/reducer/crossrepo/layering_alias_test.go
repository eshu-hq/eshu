// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"testing"

	crossrepocontract "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
)

func TestCrossRepoContractAliases(t *testing.T) {
	t.Parallel()

	if CompletionWakeLockContentionFailureClass != crossrepocontract.CompletionWakeLockContentionFailureClass {
		t.Fatal("CompletionWakeLockContentionFailureClass diverged from contract/cross/repo")
	}
	if CompletionWakeLockContentionStaleFailureClass != crossrepocontract.CompletionWakeLockContentionStaleFailureClass {
		t.Fatal("CompletionWakeLockContentionStaleFailureClass diverged from contract/cross/repo")
	}
}
