// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semantic

import (
	"testing"
)

func TestLayer0SemanticContract(t *testing.T) {
	row := EntityRow{RepoID: "r1"}
	if row.RepoID == "" {
		t.Fatalf("EntityRow must carry RepoID")
	}
	w := EntityWrite{}
	_ = w
	var _ EntityWriter = nil
	r := EntityWriteResult{}
	_ = r
}
