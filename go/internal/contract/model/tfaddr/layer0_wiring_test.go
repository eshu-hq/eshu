// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfaddr

import (
	"testing"
)

func TestLayer0TfaddrContract(t *testing.T) {
	if key, ok := ResourceAddressKey("aws_instance.web"); !ok || key == "" {
		t.Fatalf("ResourceAddressKey valid = %q,%v, want non-empty,true", key, ok)
	}
	if _, ok := ResourceAddressKey(""); ok {
		t.Fatalf("ResourceAddressKey empty must return false")
	}
	types := AllowlistResourceTypes()
	if len(types) == 0 {
		t.Fatalf("AllowlistResourceTypes must not be empty")
	}
	allow := AllowlistFor(types[0])
	if len(allow) == 0 {
		t.Fatalf("AllowlistFor(%q) must not be empty", types[0])
	}
	var r ResourceRow
	r.Address = "module.app.aws_instance.web"
	r.ResourceType = types[0]
	if r.Address == "" || r.ResourceType == "" {
		t.Fatalf("ResourceRow must carry fields")
	}
	stripped, _ := StripTrailingIndexSuffix("aws_instance.web[0]")
	if stripped == "" {
		t.Fatalf("StripTrailingIndexSuffix must return non-empty")
	}
}
