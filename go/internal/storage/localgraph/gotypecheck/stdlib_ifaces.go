// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"go/token"
	"go/types"

	"golang.org/x/tools/go/packages"
)

// buildSynthesizedStdlibInterfaces constructs signature-exact Go stdlib
// interfaces that may be satisfied without importing their declaring package or
// that stdlib asserts via anonymous/unexported interfaces (Arbiter Fork B).
func buildSynthesizedStdlibInterfaces(pkgs []*packages.Package) []namedInterfaceInfo {
	errType := types.Universe.Lookup("error").Type()
	stringType := types.Typ[types.String]
	boolType := types.Typ[types.Bool]
	byteSlice := types.NewSlice(types.Typ[types.Byte])

	makeMethod := func(name string, params, results []*types.Var) *types.Func {
		sig := types.NewSignatureType(nil, nil, nil, types.NewTuple(params...), types.NewTuple(results...), false)
		return types.NewFunc(token.NoPos, nil, name, sig)
	}
	param := func(t types.Type) *types.Var {
		return types.NewParam(token.NoPos, nil, "", t)
	}
	makeIface := func(pkgPath, name string, methods ...*types.Func) namedInterfaceInfo {
		iface := types.NewInterfaceType(methods, nil)
		iface.Complete()
		return namedInterfaceInfo{
			iface:   iface,
			name:    name,
			pkgPath: pkgPath,
		}
	}

	out := []namedInterfaceInfo{
		makeIface("fmt", "Stringer",
			makeMethod("String", nil, []*types.Var{param(stringType)}),
		),
		makeIface("fmt", "GoStringer",
			makeMethod("GoString", nil, []*types.Var{param(stringType)}),
		),
		makeIface("encoding", "TextMarshaler",
			makeMethod("MarshalText", nil, []*types.Var{param(byteSlice), param(errType)}),
		),
		makeIface("encoding", "TextUnmarshaler",
			makeMethod("UnmarshalText", []*types.Var{param(byteSlice)}, []*types.Var{param(errType)}),
		),
		makeIface("encoding", "BinaryMarshaler",
			makeMethod("MarshalBinary", nil, []*types.Var{param(byteSlice), param(errType)}),
		),
		makeIface("encoding", "BinaryUnmarshaler",
			makeMethod("UnmarshalBinary", []*types.Var{param(byteSlice)}, []*types.Var{param(errType)}),
		),
		makeIface("encoding/json", "Marshaler",
			makeMethod("MarshalJSON", nil, []*types.Var{param(byteSlice), param(errType)}),
		),
		makeIface("encoding/json", "Unmarshaler",
			makeMethod("UnmarshalJSON", []*types.Var{param(byteSlice)}, []*types.Var{param(errType)}),
		),
		makeIface("encoding/json", "interface{ IsZero() bool }",
			makeMethod("IsZero", nil, []*types.Var{param(boolType)}),
		),
		makeIface("encoding/gob", "GobEncoder",
			makeMethod("GobEncode", nil, []*types.Var{param(byteSlice), param(errType)}),
		),
		makeIface("encoding/gob", "GobDecoder",
			makeMethod("GobDecode", []*types.Var{param(byteSlice)}, []*types.Var{param(errType)}),
		),
		// flag.boolFlag requires both flag.Value (String, Set) and IsBoolFlag.
		makeIface("flag", "interface{ Value; IsBoolFlag() bool }",
			makeMethod("String", nil, []*types.Var{param(stringType)}),
			makeMethod("Set", []*types.Var{param(stringType)}, []*types.Var{param(errType)}),
			makeMethod("IsBoolFlag", nil, []*types.Var{param(boolType)}),
		),
		makeIface("net", "interface{ CloseWrite() error }",
			makeMethod("CloseWrite", nil, []*types.Var{param(errType)}),
		),
	}

	httpPkg, timePkg := findImportedStdlibPkgs(pkgs)
	if httpPkg != nil {
		out = append(out,
			makeIface("net/http", "interface{ FlushError() error }",
				makeMethod("FlushError", nil, []*types.Var{param(errType)}),
			),
			makeIface("net/http", "interface{ EnableFullDuplex() error }",
				makeMethod("EnableFullDuplex", nil, []*types.Var{param(errType)}),
			),
			makeIface("net/http", "interface{ CloseIdleConnections() }",
				makeMethod("CloseIdleConnections", nil, nil),
			),
		)
		if rwObj := httpPkg.Scope().Lookup("ResponseWriter"); rwObj != nil {
			out = append(out, makeIface("net/http", "interface{ Unwrap() http.ResponseWriter }",
				makeMethod("Unwrap", nil, []*types.Var{param(rwObj.Type())}),
			))
		}
		if timePkg != nil {
			if timeObj := timePkg.Scope().Lookup("Time"); timeObj != nil {
				timeType := timeObj.Type()
				out = append(out,
					makeIface("net/http", "interface{ SetReadDeadline(time.Time) error }",
						makeMethod("SetReadDeadline", []*types.Var{param(timeType)}, []*types.Var{param(errType)}),
					),
					makeIface("net/http", "interface{ SetWriteDeadline(time.Time) error }",
						makeMethod("SetWriteDeadline", []*types.Var{param(timeType)}, []*types.Var{param(errType)}),
					),
				)
			}
		}
	}

	return out
}

func findImportedStdlibPkgs(pkgs []*packages.Package) (httpPkg, timePkg *types.Package) {
	seen := make(map[*types.Package]struct{})
	var walk func(tp *types.Package)
	walk = func(tp *types.Package) {
		if tp == nil {
			return
		}
		if _, ok := seen[tp]; ok {
			return
		}
		seen[tp] = struct{}{}
		switch tp.Path() {
		case "net/http":
			httpPkg = tp
		case "time":
			timePkg = tp
		}
		for _, imp := range tp.Imports() {
			walk(imp)
		}
	}
	for _, pkg := range pkgs {
		if pkg == nil {
			continue
		}
		if pkg.Types != nil {
			walk(pkg.Types)
		}
		for _, imp := range pkg.Imports {
			if imp != nil && imp.Types != nil {
				walk(imp.Types)
			}
		}
	}
	return httpPkg, timePkg
}
