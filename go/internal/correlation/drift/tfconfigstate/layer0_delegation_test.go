// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"
)

// TestLayer0TfconfigstateDelegation pins the Layer 0 inversion: this package
// owns no address or allowlist logic of its own — ResourceRow is tfaddr's
// type and every function below forwards to tfaddr. A local reimplementation
// with the same behavior would fail the type-identity assertion while keeping
// every behavior check green.
func TestLayer0TfconfigstateDelegation(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(ResourceRow{}) != reflect.TypeOf(tfaddr.ResourceRow{}) {
		t.Fatalf("tfconfigstate.ResourceRow = %v, want identical to %v",
			reflect.TypeOf(ResourceRow{}), reflect.TypeOf(tfaddr.ResourceRow{}))
	}

	for _, address := range []string{"aws_instance.web", "module.app.aws_instance.web[0]", "data.aws_ami.ubuntu", ""} {
		gotKey, gotOK := ResourceAddressKey(address)
		wantKey, wantOK := tfaddr.ResourceAddressKey(address)
		if gotKey != wantKey || gotOK != wantOK {
			t.Fatalf("ResourceAddressKey(%q) = (%q,%v), want (%q,%v)", address, gotKey, gotOK, wantKey, wantOK)
		}
		gotMods, gotRes, gotResOK := ParseModuleChainAndResource(address)
		wantMods, wantRes, wantResOK := tfaddr.ParseModuleChainAndResource(address)
		if gotRes != wantRes || gotResOK != wantResOK || !reflect.DeepEqual(gotMods, wantMods) {
			t.Fatalf("ParseModuleChainAndResource(%q) = (%v,%q,%v), want (%v,%q,%v)",
				address, gotMods, gotRes, gotResOK, wantMods, wantRes, wantResOK)
		}
		gotStripped, gotStripOK := StripTrailingIndexSuffix(address)
		wantStripped, wantStripOK := tfaddr.StripTrailingIndexSuffix(address)
		if gotStripped != wantStripped || gotStripOK != wantStripOK {
			t.Fatalf("StripTrailingIndexSuffix(%q) = (%q,%v), want (%q,%v)",
				address, gotStripped, gotStripOK, wantStripped, wantStripOK)
		}
	}

	gotTypes := AllowlistResourceTypes()
	wantTypes := tfaddr.AllowlistResourceTypes()
	if !reflect.DeepEqual(gotTypes, wantTypes) {
		t.Fatalf("AllowlistResourceTypes() differs from tfaddr: got %d types, want %d", len(gotTypes), len(wantTypes))
	}
	for _, resourceType := range wantTypes {
		if got, want := AllowlistFor(resourceType), tfaddr.AllowlistFor(resourceType); !reflect.DeepEqual(got, want) {
			t.Fatalf("AllowlistFor(%q) differs from tfaddr", resourceType)
		}
	}
}
