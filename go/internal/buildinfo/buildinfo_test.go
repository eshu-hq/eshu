// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package buildinfo

import (
	"bytes"
	"testing"

	sdkbuildinfo "github.com/eshu-hq/eshu-sdk/runtimecontract/buildinfo"
)

func TestAppVersionDefaultsToDevWhenEmpty(t *testing.T) {
	original := Version
	Version = "   "
	t.Cleanup(func() { Version = original })

	if got, want := AppVersion(), "dev"; got != want {
		t.Fatalf("AppVersion() = %q, want %q", got, want)
	}
}

func TestAppVersionPreservesInjectedValue(t *testing.T) {
	original := Version
	Version = "v0.0.1"
	t.Cleanup(func() { Version = original })

	if got, want := AppVersion(), "v0.0.1"; got != want {
		t.Fatalf("AppVersion() = %q, want %q", got, want)
	}
}

func TestSyncBuildVersion(t *testing.T) {
	cases := []struct {
		name, core, sdk, wantCore, wantSDK string
	}{
		{"core stamped sdk dev", "v1.0.0", "dev", "v1.0.0", "v1.0.0"},
		{"sdk stamped core dev", "dev", "v2.0.0", "v2.0.0", "v2.0.0"},
		{"both dev", "dev", "dev", "dev", "dev"},
		{"both stamped", "v3.0.0", "v3.0.0", "v3.0.0", "v3.0.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core, sdk := tc.core, tc.sdk
			syncBuildVersion(&core, &sdk)
			if core != tc.wantCore || sdk != tc.wantSDK {
				t.Fatalf("syncBuildVersion(%q,%q) = (%q,%q), want (%q,%q)", tc.core, tc.sdk, core, sdk, tc.wantCore, tc.wantSDK)
			}
		})
	}
}

func TestAppVersionPropagatesMutationToSDKAndRestores(t *testing.T) {
	origCore, origSDK := Version, sdkbuildinfo.Version
	t.Cleanup(func() { Version = origCore; sdkbuildinfo.Version = origSDK })
	Version = "v9.9.9"
	sdkbuildinfo.Version = "dev"
	if got := AppVersion(); got != "v9.9.9" {
		t.Fatalf("AppVersion() = %q, want v9.9.9", got)
	}
	if sdkbuildinfo.Version != "dev" {
		t.Fatalf("sdk Version = %q after call, want restored dev", sdkbuildinfo.Version)
	}
	// Fast equal path.
	Version = sdkbuildinfo.Version
	if got := AppVersion(); got != sdkbuildinfo.AppVersion() {
		t.Fatalf("AppVersion() = %q, want SDK %q", got, sdkbuildinfo.AppVersion())
	}
}

func TestPrintVersionFlagPropagatesMutationToSDKAndRestores(t *testing.T) {
	origCore, origSDK := Version, sdkbuildinfo.Version
	t.Cleanup(func() { Version = origCore; sdkbuildinfo.Version = origSDK })
	Version = "v8.8.8"
	sdkbuildinfo.Version = "dev"
	var buf bytes.Buffer
	handled, err := PrintVersionFlag([]string{"--version"}, &buf, "eshu")
	if err != nil || !handled {
		t.Fatalf("PrintVersionFlag = (%v,%v)", handled, err)
	}
	if got, want := buf.String(), "eshu v8.8.8\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
	if sdkbuildinfo.Version != "dev" {
		t.Fatalf("sdk Version = %q after call, want restored dev", sdkbuildinfo.Version)
	}
	// Fast equal path.
	Version = sdkbuildinfo.Version
	buf.Reset()
	handled, err = PrintVersionFlag([]string{"--format", "json"}, &buf, "eshu")
	if err != nil || handled || buf.Len() != 0 {
		t.Fatalf("equal-path PrintVersionFlag = (%v,%v,%q)", handled, err, buf.String())
	}
}

func TestSyncBuildVersionMakesSDKAppVersionSeeCoreStamp(t *testing.T) {
	core, sdk := "v7.7.7", "dev"
	syncBuildVersion(&core, &sdk)
	orig := sdkbuildinfo.Version
	sdkbuildinfo.Version = sdk
	t.Cleanup(func() { sdkbuildinfo.Version = orig })
	if got := sdkbuildinfo.AppVersion(); got != "v7.7.7" {
		t.Fatalf("sdk AppVersion() = %q, want v7.7.7", got)
	}
}
