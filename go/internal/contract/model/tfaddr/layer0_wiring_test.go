// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfaddr

import (
	"testing"
)

func TestLayer0TfaddrContract(t *testing.T) {
	if key, ok := ResourceAddressKey("aws_instance.web"); !ok || key != "aws_instance.web" {
		t.Fatalf("ResourceAddressKey valid = %q,%v, want %q,true", key, ok, "aws_instance.web")
	}
	if _, ok := ResourceAddressKey(""); ok {
		t.Fatalf("ResourceAddressKey empty must return false")
	}
	allow := AllowlistFor("aws_lb_target_group")
	if len(allow) == 0 {
		t.Fatalf(`AllowlistFor("aws_lb_target_group") must not be empty`)
	}
	var r ResourceRow
	r.Address = "module.app.aws_instance.web"
	r.ResourceType = "aws_lb_target_group"
	if r.Address == "" || r.ResourceType == "" {
		t.Fatalf("ResourceRow must carry fields")
	}
	if stripped, _ := StripTrailingIndexSuffix("aws_instance.web[0]"); stripped != "aws_instance.web" {
		t.Fatalf("StripTrailingIndexSuffix = %q, want %q", stripped, "aws_instance.web")
	}
	if key, ok := ResourceAddressKey("module.app.aws_instance.web[0]"); !ok || key != "aws_instance.web" {
		t.Fatalf("ResourceAddressKey with module and index = %q,%v, want aws_instance.web,true", key, ok)
	}
}
