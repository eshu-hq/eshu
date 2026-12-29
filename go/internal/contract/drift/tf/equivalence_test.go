// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tf

import "testing"

func TestAddressAndTypesSurface(t *testing.T) {
	if TerraformConfigStateDriftPackName == "" {
		t.Fatal("pack name must be non-empty")
	}
	key, ok := ResourceAddressKey(`module.app["a.b"].aws_instance.web[0]`)
	if !ok || key != "aws_instance.web" {
		t.Fatalf("ResourceAddressKey = (%q, %v)", key, ok)
	}
	mods, res, ok := ParseModuleChainAndResource("module.net.module.app.aws_s3_bucket.logs[0]")
	if !ok || len(mods) != 2 || res != "aws_s3_bucket.logs" {
		t.Fatalf("ParseModuleChainAndResource = (%v, %q, %v)", mods, res, ok)
	}
	_ = AddressedRow{Config: &ResourceRow{}}
}
