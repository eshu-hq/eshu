// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import "testing"

func TestCanonicalEntityIDWithMetadataOSPackageManagersDistinct(t *testing.T) {
	t.Parallel()

	const (
		repoID  = "repository:r_12345678"
		path    = "packer/compact.pkr.json"
		section = "packer_provisioner:shell"
		name    = "openssl"
	)

	rpm11 := CanonicalEntityIDWithMetadata(repoID, path, "Variable", name, 1, map[string]any{
		"config_kind":     "dependency",
		"package_manager": "rpm",
		"section":         section,
		"value":           "1.1.1",
	})
	deb30 := CanonicalEntityIDWithMetadata(repoID, path, "Variable", name, 1, map[string]any{
		"config_kind":     "dependency",
		"package_manager": "deb",
		"section":         section,
		"value":           "3.0.13",
	})
	debSameVer := CanonicalEntityIDWithMetadata(repoID, path, "Variable", name, 1, map[string]any{
		"config_kind":     "dependency",
		"package_manager": "deb",
		"section":         section,
		"value":           "1.1.1",
	})
	apkUnpinned := CanonicalEntityIDWithMetadata(repoID, path, "Variable", name, 1, map[string]any{
		"config_kind":     "dependency",
		"package_manager": "apk",
		"section":         section,
		"value":           "",
	})
	osPkg := CanonicalEntityIDWithMetadata(repoID, path, "Variable", name, 1, map[string]any{
		"config_kind":     "dependency",
		"package_manager": "os",
		"section":         section,
		"value":           "3.0.13",
	})
	genericPkg := CanonicalEntityIDWithMetadata(repoID, path, "Variable", name, 1, map[string]any{
		"config_kind":     "dependency",
		"package_manager": "generic",
		"section":         section,
		"value":           "3.0.13",
	})

	ids := []string{rpm11, deb30, debSameVer, apkUnpinned, osPkg, genericPkg}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate EntityID %q among %#v", id, ids)
		}
		seen[id] = true
		if legacy := CanonicalEntityID(repoID, path, "Variable", name, 1); id == legacy {
			t.Fatalf("EntityID %q unexpectedly matched legacy line-keyed ID", id)
		}
	}

	// Reordering (line change only) must preserve the ID.
	reordered := CanonicalEntityIDWithMetadata(repoID, path, "Variable", name, 99, map[string]any{
		"config_kind":     "dependency",
		"package_manager": "rpm",
		"section":         section,
		"value":           "1.1.1",
	})
	if reordered != rpm11 {
		t.Fatalf("reordered EntityID = %q, want %q", reordered, rpm11)
	}
}
