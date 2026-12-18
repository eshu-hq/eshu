// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// stubOwnershipReadStore is a non-nil db.ReadStore: NewOwnershipHandler only
// passes the reader through to its Postgres-backed ports without querying,
// so the embedded nil store is never exercised.
type stubOwnershipReadStore struct {
	db.ReadStore
}

// TestNewOwnershipHandler proves the ownership composition root wires the
// service-catalog correlations and the #12977 Leg 1b Terraform-state ARN
// fallback stores when a reader is present, and leaves all three nil for a
// graph-only handler when it is absent.
func TestNewOwnershipHandler(t *testing.T) {
	t.Parallel()

	t.Run("nil reader disables postgres ports", func(t *testing.T) {
		t.Parallel()

		handler := NewOwnershipHandler(nil, nil, nil, ProfileLocalFullStack, nil)
		if handler == nil {
			t.Fatal("NewOwnershipHandler() = nil, want graph-only handler")
		}
		if handler.Correlations != nil {
			t.Fatalf("Correlations = %v, want nil without a reader", handler.Correlations)
		}
		if handler.TerraformStateARNs != nil {
			t.Fatalf("TerraformStateARNs = %v, want nil without a reader", handler.TerraformStateARNs)
		}
		if handler.TerraformStateBackends != nil {
			t.Fatalf("TerraformStateBackends = %v, want nil without a reader", handler.TerraformStateBackends)
		}
	})

	t.Run("reader wires postgres ports", func(t *testing.T) {
		t.Parallel()

		handler := NewOwnershipHandler(nil, nil, stubOwnershipReadStore{}, ProfileLocalFullStack, nil)
		if handler.Correlations == nil {
			t.Fatal("Correlations = nil, want wired store")
		}
		if handler.TerraformStateARNs == nil {
			t.Fatal("TerraformStateARNs = nil, want wired active-state ARN lookup")
		}
		if handler.TerraformStateBackends == nil {
			t.Fatal("TerraformStateBackends = nil, want wired backend-ownership resolver")
		}
	})
}
