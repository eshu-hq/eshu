// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preparse

import "testing"

func TestConfigDigestChangesForSCIPArtifactsAndGoTypesDisabled(t *testing.T) {
	t.Parallel()

	base := ConfigDigest(Config{})
	if got := ConfigDigest(Config{GoTypesDisabled: true}); got == base {
		t.Fatalf("GoTypesDisabled=true digest %q == base %q", got, base)
	}
	if got := ConfigDigest(Config{SCIPArtifactPaths: []string{"/ci/index.scip"}}); got == base {
		t.Fatalf("SCIPArtifactPaths digest %q == base %q", got, base)
	}
	d1 := ConfigDigest(Config{SCIPArtifactDigests: []string{"/ci/index.scip|aaa|false"}})
	d2 := ConfigDigest(Config{SCIPArtifactDigests: []string{"/ci/index.scip|bbb|false"}})
	if d1 == base || d1 == d2 {
		t.Fatalf("SCIPArtifactDigests did not distinguish content changes: base=%q d1=%q d2=%q", base, d1, d2)
	}
	if _, ok := FoldedEnvKeys["ESHU_SCIP_ARTIFACT_PATHS"]; !ok {
		t.Fatalf("ESHU_SCIP_ARTIFACT_PATHS missing from FoldedEnvKeys")
	}
	if _, ok := FoldedEnvKeys["ESHU_GO_TYPES_ENABLED"]; !ok {
		t.Fatalf("ESHU_GO_TYPES_ENABLED missing from FoldedEnvKeys")
	}
}
