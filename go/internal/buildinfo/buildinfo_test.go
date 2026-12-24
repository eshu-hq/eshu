// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package buildinfo

import (
	"bytes"
	"fmt"
	"runtime/debug"
	"sync"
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
		{"both stamped differently core wins", "v1.0.0", "v2.0.0", "v1.0.0", "v1.0.0"},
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

func TestAppVersionMismatchNeverMutatesSDKVersion(t *testing.T) {
	origCore, origSDK := Version, sdkbuildinfo.Version
	t.Cleanup(func() { Version = origCore; sdkbuildinfo.Version = origSDK })
	Version = "v9.9.9"
	sdkbuildinfo.Version = "dev"
	if got := AppVersion(); got != "v9.9.9" {
		t.Fatalf("AppVersion() = %q, want v9.9.9", got)
	}
	if sdkbuildinfo.Version != "dev" {
		t.Fatalf("sdk Version = %q after call, want untouched dev", sdkbuildinfo.Version)
	}
	if got := sdkbuildinfo.AppVersion(); got != "dev" {
		t.Fatalf("sdk AppVersion() = %q, want its own dev", got)
	}
	// Mismatched dev core still normalizes read-only.
	Version = "dev"
	sdkbuildinfo.Version = "v5.5.5"
	if got := AppVersion(); got != "dev" {
		t.Fatalf("AppVersion() = %q, want core dev", got)
	}
	if sdkbuildinfo.Version != "v5.5.5" {
		t.Fatalf("sdk Version = %q after call, want untouched v5.5.5", sdkbuildinfo.Version)
	}
	// Fast equal path.
	Version = sdkbuildinfo.Version
	if got := AppVersion(); got != sdkbuildinfo.AppVersion() {
		t.Fatalf("AppVersion() = %q, want SDK %q", got, sdkbuildinfo.AppVersion())
	}
}

func TestPrintVersionFlagMismatchNeverMutatesSDKVersion(t *testing.T) {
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
		t.Fatalf("sdk Version = %q after call, want untouched dev", sdkbuildinfo.Version)
	}
	// Mismatch path leaves runtime args unhandled, like the SDK helper.
	for _, args := range [][]string{{"--format"}, {}, {"--version", "extra"}} {
		buf.Reset()
		handled, err = PrintVersionFlag(args, &buf, "eshu")
		if err != nil || handled || buf.Len() != 0 {
			t.Fatalf("mismatch PrintVersionFlag(%v) = (%v,%v,%q)", args, handled, err, buf.String())
		}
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

// TestVersionAccessorsConcurrentUnderMismatch proves the version accessors
// stay race-free and uncorrupted when a post-init mutation leaves Version
// and the SDK Version disagreeing: concurrent core and SDK readers must each
// observe their own var, and neither var may change under them.
func TestVersionAccessorsConcurrentUnderMismatch(t *testing.T) {
	origCore, origSDK := Version, sdkbuildinfo.Version
	t.Cleanup(func() { Version = origCore; sdkbuildinfo.Version = origSDK })
	Version = "v6.6.6"
	sdkbuildinfo.Version = "dev"

	const goroutines = 8
	const iterations = 200
	failures := make(chan string, goroutines)
	var wg sync.WaitGroup
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			for range iterations {
				if got := AppVersion(); got != "v6.6.6" {
					failures <- fmt.Sprintf("AppVersion() = %q, want v6.6.6", got)
					return
				}
				if got := sdkbuildinfo.AppVersion(); got != "dev" {
					failures <- fmt.Sprintf("sdk AppVersion() = %q, want dev", got)
					return
				}
				buf.Reset()
				handled, err := PrintVersionFlag([]string{"--version"}, &buf, "eshu")
				if err != nil || !handled || buf.String() != "eshu v6.6.6\n" {
					failures <- fmt.Sprintf("PrintVersionFlag = (%v, %v, %q)", handled, err, buf.String())
					return
				}
			}
		}()
	}
	wg.Wait()
	close(failures)
	for failure := range failures {
		t.Fatal(failure)
	}
	if sdkbuildinfo.Version != "dev" {
		t.Fatalf("sdk Version = %q after concurrent reads, want unchanged dev", sdkbuildinfo.Version)
	}
	if Version != "v6.6.6" {
		t.Fatalf("Version = %q after concurrent reads, want unchanged v6.6.6", Version)
	}
}

// TestNormalizeAppVersion pins the read-only fallback to the SDK precedence:
// stamped wins, then a real module version for a dev stamp, then dev.
func TestNormalizeAppVersion(t *testing.T) {
	module := func(version string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}}
	}
	cases := []struct {
		name string
		raw  string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{"stamped", "v1.0.0", nil, false, "v1.0.0"},
		{"stamped padded", "  v1.0.0  ", nil, false, "v1.0.0"},
		{"dev with module version", "dev", module("v2.0.0"), true, "v2.0.0"},
		{"dev with devel module", "dev", module("(devel)"), true, "dev"},
		{"dev with blank module", "dev", module("  "), true, "dev"},
		{"dev build info missing", "dev", module("v2.0.0"), false, "dev"},
		{"dev nil build info", "dev", nil, true, "dev"},
		{"empty", "", nil, false, "dev"},
		{"whitespace", "   ", module("v2.0.0"), true, "dev"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeAppVersion(tc.raw, tc.info, tc.ok); got != tc.want {
				t.Fatalf("normalizeAppVersion(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}
