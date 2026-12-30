// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	"github.com/eshu-hq/eshu/go/internal/reducer/containerimage"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestLiteralPinsMatchOwnerConstants pins the producer constants testutil
// carries as literals to their owner constants. testutil must not import
// the cicdrun or containerimage handler packages (its import set is the
// Layer-0 contract), so the builders write the values literally; this
// external test is the one place that may name both sides, and it fails
// loudly if either owner renames its constant value.
func TestLiteralPinsMatchOwnerConstants(t *testing.T) {
	t.Parallel()

	cicd := testutil.CICDRunCorrelationImpactFact(
		"pin-1", testutil.ImpactSubjectDigest, "registry.example/api@v1",
		testutil.RepositoryID, testutil.ImpactEnv, "matched",
	)
	if cicd.FactKind != cicdrun.CICDRunCorrelationFactKind {
		t.Fatalf("CICD fact kind literal = %q, want owner constant %q",
			cicd.FactKind, cicdrun.CICDRunCorrelationFactKind)
	}

	image := testutil.ContainerImageIdentityImpactFact(
		"pin-2", testutil.ImpactSubjectDigest, testutil.RepositoryID,
	)
	if got := image.Payload["identity_format"]; got != containerimage.ContainerImageIdentityFormatImageRef {
		t.Fatalf("identity_format literal = %v, want owner constant %q",
			got, containerimage.ContainerImageIdentityFormatImageRef)
	}
}
