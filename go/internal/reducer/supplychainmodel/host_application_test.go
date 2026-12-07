// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychainmodel

import (
	"testing"
)

// TestHostApplicationAnchorContract pins the anchor fields the CPE product
// path reads: a zero HostApplication carries no identity, while a decoded
// SSM row names the instance, application, and version that anchor the
// finding (#12310).
func TestHostApplicationAnchorContract(t *testing.T) {
	t.Parallel()

	var zero HostApplication
	if zero.FactID != "" || zero.InstanceID != "" || zero.Name != "" || zero.Version != "" {
		t.Fatalf("zero HostApplication = %+v, want no anchor identity", zero)
	}

	row := HostApplication{
		FactID:     "ssm-tomcat",
		InstanceID: "i-0123456789abcdef0",
		Name:       "Apache Tomcat",
		Version:    "8.5.99",
		PackageID:  "tomcat",
	}
	if row.InstanceID == "" || row.Name == "" || row.Version == "" {
		t.Fatalf("HostApplication row = %+v, want instance, name, and version anchors", row)
	}
	if row.FactID == "" {
		t.Fatalf("HostApplication row = %+v, want evidence fact identity", row)
	}
}
