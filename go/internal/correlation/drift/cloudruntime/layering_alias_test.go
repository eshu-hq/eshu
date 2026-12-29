// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import (
	"reflect"
	"testing"

	clouddrift "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
)

func TestCloudRuntimeDriftAliases(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(ResourceRow{}) != reflect.TypeOf(clouddrift.ResourceRow{}) {
		t.Fatal("ResourceRow must alias contract/drift/cloud.ResourceRow")
	}
	if reflect.TypeOf(DriftedAttribute{}) != reflect.TypeOf(clouddrift.DriftedAttribute{}) {
		t.Fatal("DriftedAttribute must alias contract/drift/cloud.DriftedAttribute")
	}
}
