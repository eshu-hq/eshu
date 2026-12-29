// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package alert

import (
	"testing"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
)

func TestSupportsKeyMatches(t *testing.T) {
	t.Parallel()

	canonicalID, err := packageidentity.PackageIDFromPURL("pkg:npm/lodash")
	if err != nil || canonicalID == "" {
		t.Fatalf("PackageIDFromPURL(pkg:npm/lodash) = (%q, %v)", canonicalID, err)
	}
	filter := SecurityAlertReconciliationFactFilter{
		PackageIDs: []string{"pkg:npm/lodash"},
		CVEIDs:     []string{"CVE-2025-1234"},
	}
	if !SupportsKeyMatches(filter, map[string]any{
		"package_id": canonicalID,
		"cve_id":     "cve-2025-1234",
	}) {
		t.Fatalf("expected PURL and canonical package URI %q with matching CVE to match", canonicalID)
	}
	if SupportsKeyMatches(filter, map[string]any{
		"package_id": "npm://npmjs.org/other",
		"cve_id":     "CVE-2025-1234",
	}) {
		t.Fatal("expected mismatched package to fail match")
	}
}
