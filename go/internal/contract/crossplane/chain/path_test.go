// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanepath

import "testing"

func TestIsExcludedPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		path string
		want bool
	}{
		{name: "empty path is not excluded", path: "", want: false},
		{name: "whitespace-only path is not excluded", path: "   \t  ", want: false},
		{name: "production xrd path", path: "apis/database/xrd.yaml", want: false},
		{name: "production composition path", path: "compositions/rds/composition.yaml", want: false},
		{name: "substring attestations is not tests", path: "attestations/xrd.yaml", want: false},
		{name: "substring my-tests is not tests", path: "my-tests/xrd.yaml", want: false},
		{name: "substring examples-prod is not examples", path: "examples-prod/xrd.yaml", want: false},
		{name: "basename literally testdata without excluded dir", path: "testdata", want: false},
		{name: "basename literally patch.yaml without hyphen", path: "overlays/patch.yaml", want: false},
		{name: "testdata top-level dir", path: "testdata/xrd.yaml", want: true},
		{name: "testdata nested dir", path: "pkg/crossplane/testdata/composition.yaml", want: true},
		{name: "tests dir mixed case", path: "Crossplane/Tests/claim.yaml", want: true},
		{name: "examples dir", path: "apis/examples/rds-claim.yaml", want: true},
		{name: "__fixtures__ dir", path: "manifests/__fixtures__/xrd.yaml", want: true},
		{name: "windows separators normalized", path: `pkg\testdata\xrd.yaml`, want: true},
		{name: "leading dot-slash and slash stripped", path: "  ././testdata/xrd.yaml  ", want: true},
		{name: "leading slash stripped", path: "/examples/claim.yaml", want: true},
		{name: "kustomize -patch.yaml suffix", path: "overlays/prod/rds-patch.yaml", want: true},
		{name: "kustomize -patch.yml suffix uppercase", path: "overlays/prod/RDS-PATCH.YML", want: true},
		{name: "kustomize -patch.yaml at root", path: "xrd-patch.yaml", want: true},
		{name: "singular example dir xr", path: "example/xr.yaml", want: true},
		{name: "singular example dir composition", path: "example/composition.yaml", want: true},
		{name: "singular example dir nested mixed case", path: "apis/Example/claim.yaml", want: true},
		{name: "singular test dir nested", path: "pkg/test/claim.yaml", want: true},
		{name: "singular test dir mixed case", path: "TEST/xrd.yaml", want: true},
		{name: "substring ab-test-proxy is not test", path: "api-node-ab-test-proxy/xrd.yaml", want: false},
		{name: "substring example-prod is not example", path: "example-prod/xrd.yaml", want: false},
		{name: "basename literally example without excluded dir", path: "example", want: false},
		{name: "basename literally test without excluded dir", path: "test", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsExcludedPath(tc.path); got != tc.want {
				t.Fatalf("IsExcludedPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}
