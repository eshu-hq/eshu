// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"testing"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

// TestIndexUsesLayer0DomainPort pins the Wave 1A inversion: the container
// image identity kinds and result statuses the index SQL embeds resolve to
// the identical Layer 0 definitions.
func TestIndexUsesLayer0DomainPort(t *testing.T) {
	t.Parallel()

	if contractdomain.ContainerImageIdentityFactKind != "reducer_container_image_identity" {
		t.Fatalf("ContainerImageIdentityFactKind = %q", contractdomain.ContainerImageIdentityFactKind)
	}
	if contractdomain.ResultStatusSucceeded != "succeeded" {
		t.Fatalf("ResultStatusSucceeded = %q", contractdomain.ResultStatusSucceeded)
	}
	if contractdomain.ContainerImageIdentityExactDigest != "exact_digest" {
		t.Fatalf("ContainerImageIdentityExactDigest = %q", contractdomain.ContainerImageIdentityExactDigest)
	}
}
