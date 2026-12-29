// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"fmt"
	"testing"
)

func TestParseAndIsActivationConfiguration(t *testing.T) {
	t.Parallel()

	if IsActivationConfiguration("") || IsActivationConfiguration(`{"target":"in-tree"}`) {
		t.Fatal("blank and unrelated documents must not be classified as activation configs")
	}
	valid := fmt.Sprintf(`{"schema_version":%q,"component_id":"comp-1","component_version":"1.0.0","manifest_digest":"sha256:abc","config_handle":"h1","runtime":{"sdk_protocol":%q,"adapter":%q}}`,
		ActivationConfigSchema, CollectorSDKProtocolV1Alpha1, RuntimeAdapterProcess)
	cfg, ok, err := ParseActivationConfig(valid)
	if err != nil || !ok || cfg.ComponentID != "comp-1" {
		t.Fatalf("ParseActivationConfig(valid) = (%+v, %v, %v)", cfg, ok, err)
	}
	if !IsActivationConfiguration(valid) {
		t.Fatal("valid activation document must return IsActivationConfiguration=true")
	}
	if !IsActivationConfiguration(`{"schema_version":"eshu.component.instance.v1"}`) {
		t.Fatal("incomplete activation document must still return IsActivationConfiguration=true")
	}
}
