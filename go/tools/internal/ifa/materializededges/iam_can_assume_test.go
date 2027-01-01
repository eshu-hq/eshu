// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

// TestResolveIAMCanAssumeMaterializedEdgesUsesBundledRulePack proves the
// iam_can_assume vacuity guard now evaluates the bundled Wave 0B pack against
// the cataloged Odù and reproduces the expected CAN_ASSUME set, including the
// deny, wildcard, service-principal, foreign, ghost-source, and self-assume
// statements that must emit no edge.
func TestResolveIAMCanAssumeMaterializedEdgesUsesBundledRulePack(t *testing.T) {
	t.Parallel()

	odu := ifa.IAMCanAssumeFamilyOdu().Odu
	ok, detail := resolveIAMCanAssumeMaterializedEdges(odu, iamCanAssumeExpectedEdgesPath(repoRootDir(t)))
	if !ok {
		t.Fatalf("bundled iam_can_assume pack failed the family guard: %s", detail)
	}
	if !strings.Contains(detail, "bundled iam_can_assume pack reproduces the expected") {
		t.Fatalf("guard detail = %q, want bundled-pack success text", detail)
	}

	ok, detail = resolveIAMCanAssumeMaterializedEdges(&odu, iamCanAssumeExpectedEdgesPath(repoRootDir(t)))
	if !ok {
		t.Fatalf("pointer fixture failed the family guard: %s", detail)
	}
}

// TestIAMCanAssumeFixtureFactsFailsClosed proves a missing, non-struct, or
// empty fixture cannot green the guard.
func TestIAMCanAssumeFixtureFactsFailsClosed(t *testing.T) {
	t.Parallel()

	if _, _, problem := iamCanAssumeFixtureFacts(nil); problem == "" {
		t.Fatal("nil fixture accepted")
	}
	if _, _, problem := iamCanAssumeFixtureFacts("not-a-scenario"); problem == "" {
		t.Fatal("non-struct fixture accepted")
	}

	ok, detail := resolveIAMCanAssumeMaterializedEdges(ifa.IAMCanAssumeFamilyOdu().Odu, "")
	if ok {
		t.Fatal("missing expected-edges path accepted")
	}
	if detail == "" {
		t.Fatal("missing expected-edges path returned an empty problem")
	}

	empty := ifa.IAMCanAssumeFamilyOdu().Odu
	empty.Facts = []facts.Envelope{}
	ok, detail = resolveIAMCanAssumeMaterializedEdges(empty, iamCanAssumeExpectedEdgesPath(repoRootDir(t)))
	if ok {
		t.Fatal("fixture with no facts accepted")
	}
	if !strings.Contains(detail, "carries no facts") {
		t.Fatalf("empty-facts detail = %q, want carries no facts", detail)
	}
}
