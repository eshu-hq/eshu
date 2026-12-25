// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sdklockstep

import (
	"fmt"
	"go/constant"
	"math"
	"reflect"
	"slices"
)

type constValue struct {
	kind constant.Kind
	str  string
	i64  int64
	u64  uint64
	isU  bool
	f64  float64
	b    bool
	raw  string
}

func (v constValue) equal(other constValue) bool {
	if v.kind != other.kind {
		return false
	}
	switch v.kind {
	case constant.String:
		return v.str == other.str
	case constant.Int:
		return v.isU == other.isU && v.i64 == other.i64 && v.u64 == other.u64
	case constant.Float:
		return v.f64 == other.f64
	case constant.Bool:
		return v.b == other.b
	default:
		return false
	}
}

func fromConstant(v constant.Value) (constValue, error) {
	switch v.Kind() {
	case constant.String:
		return constValue{kind: constant.String, str: constant.StringVal(v), raw: v.ExactString()}, nil
	case constant.Int:
		if i, ok := constant.Int64Val(v); ok {
			return constValue{kind: constant.Int, i64: i, raw: v.ExactString()}, nil
		}
		if u, ok := constant.Uint64Val(v); ok {
			return constValue{kind: constant.Int, u64: u, isU: true, raw: v.ExactString()}, nil
		}
		return constValue{}, fmt.Errorf("integer constant %s overflows int64/uint64", v.ExactString())
	case constant.Float:
		f, _ := constant.Float64Val(v)
		return constValue{kind: constant.Float, f64: f, raw: v.ExactString()}, nil
	case constant.Bool:
		return constValue{kind: constant.Bool, b: constant.BoolVal(v), raw: v.ExactString()}, nil
	default:
		return constValue{}, fmt.Errorf("unsupported constant kind %v (%s)", v.Kind(), v.ExactString())
	}
}

func fromRuntimeValue(v any) (constValue, error) {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return constValue{}, fmt.Errorf("nil value")
	}
	switch rv.Kind() {
	case reflect.String:
		s := rv.String()
		return constValue{kind: constant.String, str: s, raw: fmt.Sprintf("%q", s)}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		i := rv.Int()
		return constValue{kind: constant.Int, i64: i, raw: fmt.Sprintf("%d", i)}, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		u := rv.Uint()
		if u <= math.MaxInt64 {
			return constValue{kind: constant.Int, i64: int64(u), raw: fmt.Sprintf("%d", u)}, nil
		}
		return constValue{kind: constant.Int, u64: u, isU: true, raw: fmt.Sprintf("%d", u)}, nil
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		return constValue{kind: constant.Float, f64: f, raw: fmt.Sprintf("%g", f)}, nil
	case reflect.Bool:
		b := rv.Bool()
		return constValue{kind: constant.Bool, b: b, raw: fmt.Sprintf("%t", b)}, nil
	default:
		return constValue{}, fmt.Errorf("unsupported runtime type %T", v)
	}
}

func compareConsts(
	localPkg string,
	sdkPkg string,
	localConsts map[string]constValue,
	sdkConsts map[string]constValue,
	peerConsts map[string]map[string]constValue,
	pins map[string]Pin,
) []string {
	var errs []string
	errs = append(errs, verifyPinsAgainstLocals(localPkg, sdkPkg, localConsts, sdkConsts, pins)...)
	if len(peerConsts) == 0 {
		errs = append(errs, verifyWholeSDKLockstep(sdkPkg, sdkConsts, pins)...)
	} else {
		errs = append(errs, verifyPartitionedSDKLockstep(localPkg, sdkPkg, sdkConsts, peerConsts, pins)...)
	}
	return errs
}

func verifyPinsAgainstLocals(
	localPkg string,
	sdkPkg string,
	localConsts map[string]constValue,
	sdkConsts map[string]constValue,
	pins map[string]Pin,
) []string {
	var errs []string
	if len(pins) != len(localConsts) {
		errs = append(errs, fmt.Sprintf(
			"sdklockstep: %s pin table has %d entries, local package exports %d wire constants; keep them in lockstep",
			localPkg, len(pins), len(localConsts),
		))
	}

	for _, name := range sortedKeys(pins) {
		errs = append(errs, verifyOnePin(localPkg, sdkPkg, name, pins[name], localConsts, sdkConsts)...)
	}

	for _, name := range sortedKeys(localConsts) {
		if _, ok := pins[name]; !ok {
			errs = append(errs, fmt.Sprintf(
				"sdklockstep: %s.%s = %s is missing from pin table",
				localPkg, name, localConsts[name].raw,
			))
		}
	}
	return errs
}

func verifyOnePin(
	localPkg string,
	sdkPkg string,
	name string,
	pin Pin,
	localConsts map[string]constValue,
	sdkConsts map[string]constValue,
) []string {
	var errs []string
	localVal, err := fromRuntimeValue(pin.Local)
	if err != nil {
		return []string{fmt.Sprintf("sdklockstep: pin %s Local: %v", name, err)}
	}
	sdkVal, err := fromRuntimeValue(pin.SDK)
	if err != nil {
		return []string{fmt.Sprintf("sdklockstep: pin %s SDK: %v", name, err)}
	}
	wantVal, err := fromRuntimeValue(pin.Want)
	if err != nil {
		return []string{fmt.Sprintf("sdklockstep: pin %s Want: %v", name, err)}
	}

	if reflect.TypeOf(pin.Local) != reflect.TypeOf(pin.SDK) {
		errs = append(errs, fmt.Sprintf(
			"sdklockstep: %s.%s type %T != %s.%s type %T",
			localPkg, name, pin.Local, sdkPkg, name, pin.SDK,
		))
	}
	if !localVal.equal(sdkVal) {
		errs = append(errs, fmt.Sprintf(
			"sdklockstep: %s.%s = %s != %s.%s = %s",
			localPkg, name, localVal.raw, sdkPkg, name, sdkVal.raw,
		))
	}
	if !localVal.equal(wantVal) {
		errs = append(errs, fmt.Sprintf(
			"sdklockstep: %s.%s = %s (sdk=%s), want historic literal %s",
			localPkg, name, localVal.raw, sdkVal.raw, wantVal.raw,
		))
	}

	if astLocal, ok := localConsts[name]; !ok {
		errs = append(errs, fmt.Sprintf("sdklockstep: pin %s is not exported by %s", name, localPkg))
	} else if !astLocal.equal(wantVal) {
		errs = append(errs, fmt.Sprintf(
			"sdklockstep: inspected %s.%s = %s, want historic literal %s",
			localPkg, name, astLocal.raw, wantVal.raw,
		))
	}

	if astSDK, ok := sdkConsts[name]; !ok {
		errs = append(errs, fmt.Sprintf("sdklockstep: pin %s is not exported by %s", name, sdkPkg))
	} else if !astSDK.equal(wantVal) {
		errs = append(errs, fmt.Sprintf(
			"sdklockstep: inspected %s.%s = %s, want historic literal %s",
			sdkPkg, name, astSDK.raw, wantVal.raw,
		))
	}
	return errs
}

func verifyWholeSDKLockstep(
	sdkPkg string,
	sdkConsts map[string]constValue,
	pins map[string]Pin,
) []string {
	var errs []string
	if len(pins) != len(sdkConsts) {
		errs = append(errs, fmt.Sprintf(
			"sdklockstep: pin table has %d entries, %s exports %d constants; keep them in lockstep",
			len(pins), sdkPkg, len(sdkConsts),
		))
	}
	for _, name := range sortedKeys(sdkConsts) {
		if _, ok := pins[name]; !ok {
			errs = append(errs, fmt.Sprintf(
				"sdklockstep: %s.%s = %s is missing from pin table",
				sdkPkg, name, sdkConsts[name].raw,
			))
		}
	}
	return errs
}

func verifyPartitionedSDKLockstep(
	localPkg string,
	sdkPkg string,
	sdkConsts map[string]constValue,
	peerConsts map[string]map[string]constValue,
	pins map[string]Pin,
) []string {
	var errs []string
	owner := make(map[string]string, len(sdkConsts))
	for _, name := range sortedKeys(pins) {
		owner[name] = localPkg
	}

	peerTotal := 0
	for _, peerPkg := range sortedKeys(peerConsts) {
		consts := peerConsts[peerPkg]
		peerTotal += len(consts)
		for _, name := range sortedKeys(consts) {
			if prev, dup := owner[name]; dup {
				errs = append(errs, fmt.Sprintf(
					"sdklockstep: %s.%s is claimed by both %s and %s",
					sdkPkg, name, prev, peerPkg,
				))
				continue
			}
			owner[name] = peerPkg
			if sdkVal, ok := sdkConsts[name]; !ok {
				errs = append(errs, fmt.Sprintf(
					"sdklockstep: peer %s.%s is not exported by %s",
					peerPkg, name, sdkPkg,
				))
			} else if !consts[name].equal(sdkVal) {
				errs = append(errs, fmt.Sprintf(
					"sdklockstep: peer %s.%s = %s != %s.%s = %s",
					peerPkg, name, consts[name].raw, sdkPkg, name, sdkVal.raw,
				))
			}
		}
	}

	if len(pins)+peerTotal != len(sdkConsts) {
		errs = append(errs, fmt.Sprintf(
			"sdklockstep: partition covers %d constants (%d in %s + %d in peers), %s exports %d; keep them in lockstep",
			len(pins)+peerTotal, len(pins), localPkg, peerTotal, sdkPkg, len(sdkConsts),
		))
	}

	for _, name := range sortedKeys(sdkConsts) {
		if _, ok := owner[name]; !ok {
			errs = append(errs, fmt.Sprintf(
				"sdklockstep: %s.%s = %s is missing from partition (%s and peers)",
				sdkPkg, name, sdkConsts[name].raw, localPkg,
			))
		}
	}
	return errs
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
