// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sdklockstep

import (
	"go/constant"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdktruth "github.com/eshu-hq/eshu-sdk/runtimecontract/truth"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
)

func TestCompareConstsFailureModes(t *testing.T) {
	t.Parallel()

	type sampleEnum string
	type otherEnum string

	const (
		strA sampleEnum = "alpha"
		strB sampleEnum = "beta"
		dur             = 5 * time.Minute
		flt             = 0.95
		flag            = true
	)

	flagConst, err := fromConstant(constant.MakeBool(flag))
	if err != nil {
		t.Fatalf("fromConstant(bool): %v", err)
	}

	baseConsts := map[string]constValue{
		"Alpha": mustConst(t, strA),
		"Beta":  mustConst(t, strB),
		"Dur":   mustConst(t, dur),
		"Flt":   mustConst(t, flt),
		"Flag":  flagConst,
	}
	basePins := func() map[string]Pin {
		return map[string]Pin{
			"Alpha": {Local: strA, SDK: strA, Want: "alpha"},
			"Beta":  {Local: strB, SDK: strB, Want: "beta"},
			"Dur":   {Local: dur, SDK: dur, Want: 5 * time.Minute},
			"Flt":   {Local: flt, SDK: flt, Want: 0.95},
			"Flag":  {Local: flag, SDK: flag, Want: true},
		}
	}

	t.Run("exact_match_passes", func(t *testing.T) {
		t.Parallel()
		if errs := compareConsts("local/pkg", "sdk/pkg", baseConsts, baseConsts, nil, basePins()); len(errs) != 0 {
			t.Fatalf("expected 0 errors, got %v", errs)
		}
	})

	t.Run("missing_pin_fails_loudly", func(t *testing.T) {
		t.Parallel()
		pins := basePins()
		delete(pins, "Beta")
		errs := compareConsts("local/pkg", "sdk/pkg", baseConsts, baseConsts, nil, pins)
		assertContainsAll(t, errs, "missing from pin table", "Beta", "keep them in lockstep")
	})

	t.Run("extra_unknown_pin_fails_loudly", func(t *testing.T) {
		t.Parallel()
		pins := basePins()
		pins["Phantom"] = Pin{Local: "ghost", SDK: "ghost", Want: "ghost"}
		errs := compareConsts("local/pkg", "sdk/pkg", baseConsts, baseConsts, nil, pins)
		assertContainsAll(t, errs, "pin Phantom is not exported by local/pkg", "pin Phantom is not exported by sdk/pkg")
	})

	t.Run("drifted_literal_fails_loudly", func(t *testing.T) {
		t.Parallel()
		pins := basePins()
		pins["Alpha"] = Pin{Local: strA, SDK: strA, Want: "alpha_drifted"}
		errs := compareConsts("local/pkg", "sdk/pkg", baseConsts, baseConsts, nil, pins)
		assertContainsAll(t, errs, "Alpha", "want historic literal", "alpha_drifted")
	})

	t.Run("bool_constant_drift_fails_loudly", func(t *testing.T) {
		t.Parallel()
		pins := basePins()
		pins["Flag"] = Pin{Local: flag, SDK: flag, Want: false}
		errs := compareConsts("local/pkg", "sdk/pkg", baseConsts, baseConsts, nil, pins)
		assertContainsAll(t, errs, "Flag", "want historic literal", "false")
	})

	t.Run("sdk_adds_new_constant_fails_loudly", func(t *testing.T) {
		t.Parallel()
		sdk := map[string]constValue{
			"Alpha": baseConsts["Alpha"],
			"Beta":  baseConsts["Beta"],
			"Dur":   baseConsts["Dur"],
			"Flt":   baseConsts["Flt"],
			"Flag":  baseConsts["Flag"],
			"Gamma": mustConst(t, "gamma"),
		}
		errs := compareConsts("local/pkg", "sdk/pkg", baseConsts, sdk, nil, basePins())
		assertContainsAll(t, errs, "sdk/pkg.Gamma", "missing from pin table", "exports 6 constants")
	})

	t.Run("local_adds_unpinned_constant_fails_loudly", func(t *testing.T) {
		t.Parallel()
		local := map[string]constValue{
			"Alpha":      baseConsts["Alpha"],
			"Beta":       baseConsts["Beta"],
			"Dur":        baseConsts["Dur"],
			"Flt":        baseConsts["Flt"],
			"Flag":       baseConsts["Flag"],
			"LocalExtra": mustConst(t, "extra"),
		}
		errs := compareConsts("local/pkg", "sdk/pkg", local, baseConsts, nil, basePins())
		assertContainsAll(t, errs, "local/pkg.LocalExtra", "missing from pin table")
	})

	t.Run("type_alias_breakage_fails_loudly", func(t *testing.T) {
		t.Parallel()
		pins := basePins()
		pins["Alpha"] = Pin{Local: otherEnum("alpha"), SDK: strA, Want: "alpha"}
		errs := compareConsts("local/pkg", "sdk/pkg", baseConsts, baseConsts, nil, pins)
		assertContainsAll(t, errs, "Alpha", "otherEnum", "sampleEnum")
	})

	t.Run("local_sdk_value_drift_fails_loudly", func(t *testing.T) {
		t.Parallel()
		pins := basePins()
		pins["Alpha"] = Pin{Local: strA, SDK: strB, Want: "alpha"}
		errs := compareConsts("local/pkg", "sdk/pkg", baseConsts, baseConsts, nil, pins)
		assertContainsAll(t, errs, "local/pkg.Alpha", "sdk/pkg.Alpha")
	})

	t.Run("partitioned_sdk_exact_gap_and_overlap", func(t *testing.T) {
		t.Parallel()
		partLocal := map[string]constValue{"Alpha": baseConsts["Alpha"]}
		partPeer := map[string]map[string]constValue{
			"peer/pkg": {
				"Beta": baseConsts["Beta"],
				"Dur":  baseConsts["Dur"],
				"Flt":  baseConsts["Flt"],
				"Flag": baseConsts["Flag"],
			},
		}
		partPins := map[string]Pin{"Alpha": {Local: strA, SDK: strA, Want: "alpha"}}
		if errs := compareConsts("local/pkg", "sdk/pkg", partLocal, baseConsts, partPeer, partPins); len(errs) != 0 {
			t.Fatalf("expected clean partition, got %v", errs)
		}

		// Gap: SDK adds Gamma not claimed by local or peer.
		sdkWithGap := map[string]constValue{
			"Alpha": baseConsts["Alpha"],
			"Beta":  baseConsts["Beta"],
			"Dur":   baseConsts["Dur"],
			"Flt":   baseConsts["Flt"],
			"Flag":  baseConsts["Flag"],
			"Gamma": mustConst(t, "gamma"),
		}
		errs := compareConsts("local/pkg", "sdk/pkg", partLocal, sdkWithGap, partPeer, partPins)
		assertContainsAll(t, errs, "sdk/pkg.Gamma", "missing from partition")

		// Overlap: peer also claims Alpha.
		overlapPeer := map[string]map[string]constValue{
			"peer/pkg": {
				"Alpha": baseConsts["Alpha"],
				"Beta":  baseConsts["Beta"],
				"Dur":   baseConsts["Dur"],
				"Flt":   baseConsts["Flt"],
				"Flag":  baseConsts["Flag"],
			},
		}
		errs = compareConsts("local/pkg", "sdk/pkg", partLocal, baseConsts, overlapPeer, partPins)
		assertContainsAll(t, errs, "claimed by both")
	})
}

func TestCheckEndToEndRealPackages(t *testing.T) {
	t.Parallel()

	truthPins := func() map[string]Pin {
		return map[string]Pin{
			"LayerSourceDeclaration":         {Local: truth.LayerSourceDeclaration, SDK: sdktruth.LayerSourceDeclaration, Want: "source_declaration"},
			"LayerAppliedDeclaration":        {Local: truth.LayerAppliedDeclaration, SDK: sdktruth.LayerAppliedDeclaration, Want: "applied_declaration"},
			"LayerObservedResource":          {Local: truth.LayerObservedResource, SDK: sdktruth.LayerObservedResource, Want: "observed_resource"},
			"LayerCanonicalAsset":            {Local: truth.LayerCanonicalAsset, SDK: sdktruth.LayerCanonicalAsset, Want: "canonical_asset"},
			"TierRuntimeConfirmed":           {Local: truth.TierRuntimeConfirmed, SDK: sdktruth.TierRuntimeConfirmed, Want: "runtime_confirmed"},
			"TierProvenanceCIDeclared":       {Local: truth.TierProvenanceCIDeclared, SDK: sdktruth.TierProvenanceCIDeclared, Want: "provenance_ci_declared"},
			"TierDeclaredRef":                {Local: truth.TierDeclaredRef, SDK: sdktruth.TierDeclaredRef, Want: "declared_ref"},
			"TierConfigOnly":                 {Local: truth.TierConfigOnly, SDK: sdktruth.TierConfigOnly, Want: "config_only"},
			"ProvenanceBasisSourceContent":   {Local: truth.ProvenanceBasisSourceContent, SDK: sdktruth.ProvenanceBasisSourceContent, Want: "source_content"},
			"ProvenanceBasisGraphProjection": {Local: truth.ProvenanceBasisGraphProjection, SDK: sdktruth.ProvenanceBasisGraphProjection, Want: "graph_projection"},
			"ProvenanceBasisAssertion":       {Local: truth.ProvenanceBasisAssertion, SDK: sdktruth.ProvenanceBasisAssertion, Want: "assertion"},
			"ProvenanceBasisDerived":         {Local: truth.ProvenanceBasisDerived, SDK: sdktruth.ProvenanceBasisDerived, Want: "derived"},
		}
	}

	const (
		localTruth = "github.com/eshu-hq/eshu/go/internal/contract/truth"
		sdkTruth   = "github.com/eshu-hq/eshu-sdk/runtimecontract/truth"
	)

	if errs := Check(Spec{LocalPkg: localTruth, SDKPkg: sdkTruth, Pins: truthPins()}); len(errs) != 0 {
		t.Fatalf("exact truth pins failed: %v", errs)
	}

	missing := truthPins()
	delete(missing, "TierConfigOnly")
	errs := Check(Spec{LocalPkg: localTruth, SDKPkg: sdkTruth, Pins: missing})
	assertContainsAll(t, errs, "TierConfigOnly", "missing from pin table")

	drifted := truthPins()
	drifted["LayerCanonicalAsset"] = Pin{Local: truth.LayerCanonicalAsset, SDK: sdktruth.LayerCanonicalAsset, Want: "wrong_literal"}
	errs = Check(Spec{LocalPkg: localTruth, SDKPkg: sdkTruth, Pins: drifted})
	assertContainsAll(t, errs, "LayerCanonicalAsset", "wrong_literal")

	// Zero-constant package lockstep.
	if errs := Check(Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status/cloud",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status/cloud",
		Pins:     map[string]Pin{},
	}); len(errs) != 0 {
		t.Fatalf("zero-constant package failed: %v", errs)
	}
}

func TestFromConstantExactRationalFloat(t *testing.T) {
	t.Parallel()

	// Untyped float constants such as 0.95 are stored as exact rationals (19/20)
	// in go/constant and must compare equal to runtime float64(0.95).
	rat := constant.MakeFromLiteral("0.95", token.FLOAT, 0)
	if rat.Kind() != constant.Float {
		t.Fatalf("MakeFromLiteral(0.95) kind = %v, want Float", rat.Kind())
	}
	got, err := fromConstant(rat)
	if err != nil {
		t.Fatalf("fromConstant: %v", err)
	}
	want, err := fromRuntimeValue(0.95)
	if err != nil {
		t.Fatalf("fromRuntimeValue: %v", err)
	}
	if !got.equal(want) {
		t.Fatalf("got %+v != want %+v", got, want)
	}
}

func TestFromConstantBool(t *testing.T) {
	t.Parallel()

	for _, b := range []bool{true, false} {
		got, err := fromConstant(constant.MakeBool(b))
		if err != nil {
			t.Fatalf("fromConstant(%t): %v", b, err)
		}
		want, err := fromRuntimeValue(b)
		if err != nil {
			t.Fatalf("fromRuntimeValue(%t): %v", b, err)
		}
		if !got.equal(want) {
			t.Fatalf("got %+v != want %+v", got, want)
		}
		opposite, err := fromRuntimeValue(!b)
		if err != nil {
			t.Fatalf("fromRuntimeValue(%t): %v", !b, err)
		}
		if got.equal(opposite) {
			t.Fatalf("expected %+v != %+v", got, opposite)
		}
	}
}

func TestPackageLoadEnvFrom(t *testing.T) {
	t.Parallel()

	sep := string(os.PathListSeparator)
	goroot := filepath.Join(string(filepath.Separator), "opt", "go-toolchain")
	gorootBin := filepath.Join(goroot, "bin")
	usrBin := filepath.Join(string(filepath.Separator), "usr", "bin")

	t.Run("empty_goroot_keeps_env_unchanged", func(t *testing.T) {
		t.Parallel()
		in := []string{"FOO=bar", "PATH=" + usrBin}
		got := packageLoadEnvFrom(in, "")
		if !slices.Equal(got, in) {
			t.Fatalf("got %v, want %v", got, in)
		}
	})

	t.Run("non_empty_goroot_prepends_bin_to_path", func(t *testing.T) {
		t.Parallel()
		in := []string{"FOO=bar", "PATH=" + usrBin}
		got := packageLoadEnvFrom(in, goroot)
		want := []string{"FOO=bar", "PATH=" + gorootBin + sep + usrBin}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("already_present_goroot_bin_not_duplicated", func(t *testing.T) {
		t.Parallel()
		in := []string{"PATH=" + usrBin + sep + gorootBin}
		got := packageLoadEnvFrom(in, goroot)
		if !slices.Equal(got, in) {
			t.Fatalf("got %v, want %v", got, in)
		}
	})

	t.Run("missing_path_appends_goroot_bin", func(t *testing.T) {
		t.Parallel()
		in := []string{"FOO=bar"}
		got := packageLoadEnvFrom(in, goroot)
		want := []string{"FOO=bar", "PATH=" + gorootBin}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
}

func mustConst(t *testing.T, v any) constValue {
	t.Helper()
	cv, err := fromRuntimeValue(v)
	if err != nil {
		t.Fatalf("fromRuntimeValue(%v): %v", v, err)
	}
	return cv
}

func assertContainsAll(t *testing.T, errs []string, substrings ...string) {
	t.Helper()
	joined := strings.Join(errs, "\n")
	for _, sub := range substrings {
		if !strings.Contains(joined, sub) {
			t.Errorf("expected errors to contain %q, got:\n%s", sub, joined)
		}
	}
}
