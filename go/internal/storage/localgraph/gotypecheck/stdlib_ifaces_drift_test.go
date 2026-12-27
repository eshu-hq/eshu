// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// TestStdlibAnonymousAndUnexportedInterfaceDriftGuard proves B-P2:
// scans $(go env GOROOT)/src (excluding tests, testdata, cmd, vendor, internal,
// runtime, syscall) for anonymous interface type assertions/cases and
// unexported named interfaces with exported methods used in type assertions.
// Every discovered method signature (parameter types, variadic marker, and
// result types) must either match a live method synthesized by
// buildSynthesizedStdlibInterfaces, match an explicit error-type rule
// signature, or be explicitly reviewed in the exclusion table below so a future
// Go toolchain bump or signature typo cannot silently reopen false dead-code
// positives.
func TestStdlibAnonymousAndUnexportedInterfaceDriftGuard(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatalf("go env GOROOT: %v", err)
	}
	gorootSrc := filepath.Join(strings.TrimSpace(string(out)), "src")
	if _, statErr := os.Stat(gorootSrc); statErr != nil {
		t.Skipf("GOROOT/src unavailable at %s: %v", gorootSrc, statErr)
	}

	coveredSignatures := buildCoveredStdlibMethodSignatures()

	reviewedExclusions := map[string]string{
		"compress/lzw:Flush":                  "internal writer optimization on bufio.Writer",
		"context:AfterFunc":                   "internal context.Context fast-path",
		"crypto/cipher:NewCBCDecrypter":       "internal hardware AES-CBC acceleration hook",
		"crypto/cipher:NewCBCEncrypter":       "internal hardware AES-CBC acceleration hook",
		"crypto/cipher:NewCTR":                "internal hardware AES-CTR acceleration hook",
		"crypto/cipher:NewGCM":                "internal hardware AES-GCM acceleration hook",
		"crypto/elliptic:Unmarshal":           "internal elliptic curve fast-path",
		"crypto/elliptic:UnmarshalCompressed": "internal elliptic curve fast-path",
		"crypto/hpke:Bytes":                   "internal crypto/hpke PQ key hook",
		"crypto/tls:ConstantTimeSum":          "internal TLS MAC timing hook",
		"crypto/tls:SetIV":                    "internal TLS CBC IV hook",
		"crypto/x509:Equal":                   "covered by crypto.PrivateKey / crypto.PublicKey when crypto is imported",
		"database/sql:Compose":                "specialized sql decimal hook",
		"database/sql:Decompose":              "specialized sql decimal hook",
		"database/sql/driver:Decompose":       "specialized sql/driver decimal hook",
		"debug/dwarf:Basic":                   "internal DWARF type assertion",
		"go/parser:Pos":                       "internal go/ast.Node assertion",
		"go/types:Obj":                        "internal go/types Named/Alias assertion",
		"go/types:TypeParams":                 "internal go/types genericType assertion",
		"image:Peek":                          "bufio.Reader optimization",
		"image/gif:Flush":                     "bufio.Writer optimization",
		"image/jpeg:Flush":                    "bufio.Writer optimization",
		"image/png:Opaque":                    "image.Image fast-path optimization",
		"net/http:Available":                  "internal net/http clientconn hook",
		"net/http:CancelRequest":              "deprecated net/http.Transport hook",
		"net/http:Close":                      "covered by io.Closer",
		"net/http:ConnFromContext":            "x/net/http2 internal bridge",
		"net/http:ConnectionState":            "tls.Conn fast-path",
		"net/http:DialClientConn":             "x/net/http2/http3 internal bridge",
		"net/http:DialFromContext":            "x/net/http2 internal bridge",
		"net/http:DisableCompression":         "x/net/http2 internal bridge",
		"net/http:Err":                        "internal net/http clientconn hook",
		"net/http:ExternalRoundTrip":          "x/net/http2 internal bridge",
		"net/http:HTTP2Config":                "x/net/http2 internal bridge",
		"net/http:HandshakeContext":           "tls.Conn fast-path",
		"net/http:IdleConnTimeout":            "x/net/http2 internal bridge",
		"net/http:IdleTimeout":                "x/net/http2 internal bridge",
		"net/http:InFlight":                   "internal net/http clientconn hook",
		"net/http:IsHTTP2NoCachedConnError":   "error-type rule (HTTP2 error hook)",
		"net/http:MaxHeaderListSize":          "x/net/http2 internal bridge",
		"net/http:NewClientConn":              "x/net/http2/http3 internal bridge",
		"net/http:Ping":                       "internal net/http clientconn hook",
		"net/http:Registered":                 "x/net/http2 internal bridge",
		"net/http:Release":                    "internal net/http clientconn hook",
		"net/http:Reserve":                    "internal net/http clientconn hook",
		"net/http:RoundTrip":                  "covered by net/http.RoundTripper",
		"net/http:RoundTripErr":               "internal net/http transport hook",
		"net/http:ServeConnFunc":              "x/net/http2 internal bridge",
		"net/http:UnencryptedNetConn":         "x/net/http2 h2_bundle internal bridge",
		"os:Network":                          "os zero_copy_linux poll.FD internal hook",
		"os:PollFD":                           "os zero_copy_linux poll.FD internal hook",
		"testing:CrashPath":                   "error-type rule (testing/fuzz internal error)",
	}

	var unhandled []string
	err = filepath.WalkDir(gorootSrc, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			rel, relErr := filepath.Rel(gorootSrc, p)
			if relErr != nil || rel == "." {
				return nil
			}
			parts := strings.Split(filepath.ToSlash(rel), "/")
			if parts[0] == "cmd" || parts[0] == "vendor" || parts[0] == "runtime" || parts[0] == "syscall" ||
				slices.Contains(parts, "internal") || slices.Contains(parts, "testdata") {
				return filepath.SkipDir
			}
			unhandled = append(unhandled, scanStdlibDirForInterfaceAssertions(p, filepath.ToSlash(rel), coveredSignatures, reviewedExclusions)...)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk GOROOT/src: %v", err)
	}

	sort.Strings(unhandled)
	unhandled = slices.Compact(unhandled)
	if len(unhandled) > 0 {
		t.Fatalf("discovered unreviewed stdlib anonymous/unexported interface assertions in GOROOT/src:\n%s\nAdd each to buildSynthesizedStdlibInterfaces or reviewedExclusions.", strings.Join(unhandled, "\n"))
	}
}

func TestStdlibDriftGuardDetectsSignatureMismatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := `package sample

func check(x any) {
	_, _ = x.(interface{ FlushError() error })
	_, _ = x.(interface{ FlushError(int) error })
	_, _ = x.(interface{ FlushError(...string) error })
	_, _ = x.(interface{ Unwrap() string })
}
`
	if err := os.WriteFile(filepath.Join(dir, "sample.go"), []byte(src), 0o600); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}

	coveredSignatures := buildCoveredStdlibMethodSignatures()
	unhandled := scanStdlibDirForInterfaceAssertions(dir, "example/sample", coveredSignatures, nil)
	sort.Strings(unhandled)
	want := []string{
		"example/sample:FlushError(...string) error (sample.go)",
		"example/sample:FlushError(int) error (sample.go)",
		"example/sample:Unwrap() string (sample.go)",
	}
	if !slices.Equal(unhandled, want) {
		t.Fatalf("signature mismatch detection = %v, want %v", unhandled, want)
	}
}

func buildCoveredStdlibMethodSignatures() map[string]string {
	// Signatures covered by the general exported-methods-on-error-types rule.
	covered := map[string]string{
		"Unwrap() error":   "error-type rule (errors.Unwrap)",
		"Unwrap() []error": "error-type rule (errors.Unwrap multi)",
		"Is(error) bool":   "error-type rule (errors.Is)",
		"As(any) bool":     "error-type rule (errors.As)",
		"Timeout() bool":   "error-type rule (os/net/io/fs timeout)",
		"Temporary() bool": "error-type rule (net/url temporary)",
	}

	httpPkg := types.NewPackage("net/http", "http")
	rwType := types.NewNamed(
		types.NewTypeName(token.NoPos, httpPkg, "ResponseWriter", nil),
		types.NewInterfaceType(nil, nil).Complete(),
		nil,
	)
	httpPkg.Scope().Insert(rwType.Obj())

	timePkg := types.NewPackage("time", "time")
	timeType := types.NewNamed(
		types.NewTypeName(token.NoPos, timePkg, "Time", nil),
		types.NewStruct(nil, nil),
		nil,
	)
	timePkg.Scope().Insert(timeType.Obj())

	stubPkgs := []*packages.Package{
		{Types: httpPkg},
		{Types: timePkg},
	}
	for _, info := range buildSynthesizedStdlibInterfaces(stubPkgs) {
		for method := range info.iface.Methods() {
			sig := formatTypesFuncSignature(method)
			covered[sig] = "synthesized " + info.pkgPath + "." + info.name
		}
	}
	return covered
}

func formatTypesFuncSignature(fn *types.Func) string {
	sig, ok := fn.Type().(*types.Signature)
	if !ok {
		return fn.Name() + "()"
	}
	qf := func(p *types.Package) string {
		if p == nil {
			return ""
		}
		return p.Name()
	}
	params := make([]string, 0, sig.Params().Len())
	for i := range sig.Params().Len() {
		t := sig.Params().At(i).Type()
		if sig.Variadic() && i == sig.Params().Len()-1 {
			if slice, isSlice := t.(*types.Slice); isSlice {
				params = append(params, "..."+normalizeTypeString(types.TypeString(slice.Elem(), qf)))
				continue
			}
		}
		params = append(params, normalizeTypeString(types.TypeString(t, qf)))
	}
	results := make([]string, 0, sig.Results().Len())
	for i := range sig.Results().Len() {
		results = append(results, normalizeTypeString(types.TypeString(sig.Results().At(i).Type(), qf)))
	}
	return formatNormalizedSignature(fn.Name(), params, results)
}

func formatASTFuncSignature(pkgName, name string, ft *ast.FuncType) string {
	params := expandASTFieldList(pkgName, ft.Params)
	results := expandASTFieldList(pkgName, ft.Results)
	return formatNormalizedSignature(name, params, results)
}

func expandASTFieldList(pkgName string, fl *ast.FieldList) []string {
	if fl == nil {
		return nil
	}
	var out []string
	for _, field := range fl.List {
		typ := formatASTTypeExpr(pkgName, field.Type)
		count := len(field.Names)
		if count == 0 {
			count = 1
		}
		for range count {
			out = append(out, typ)
		}
	}
	return out
}

func formatASTTypeExpr(pkgName string, expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ellipsis:
		return "..." + formatASTTypeExpr(pkgName, e.Elt)
	case *ast.Ident:
		if pkgName != "" && ast.IsExported(e.Name) && !isGoBuiltinTypeName(e.Name) {
			return pkgName + "." + e.Name
		}
		return normalizeTypeString(e.Name)
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok {
			return id.Name + "." + e.Sel.Name
		}
		return formatASTTypeExpr(pkgName, e.X) + "." + e.Sel.Name
	case *ast.ArrayType:
		if e.Len == nil {
			return normalizeTypeString("[]" + formatASTTypeExpr(pkgName, e.Elt))
		}
		return "[" + types.ExprString(e.Len) + "]" + formatASTTypeExpr(pkgName, e.Elt)
	case *ast.StarExpr:
		return "*" + formatASTTypeExpr(pkgName, e.X)
	case *ast.InterfaceType:
		if e.Methods == nil || len(e.Methods.List) == 0 {
			return "any"
		}
		return normalizeTypeString(types.ExprString(e))
	default:
		return normalizeTypeString(types.ExprString(expr))
	}
}

func formatNormalizedSignature(name string, params, results []string) string {
	var b strings.Builder
	b.WriteString(name)
	b.WriteByte('(')
	b.WriteString(strings.Join(params, ", "))
	b.WriteByte(')')
	switch len(results) {
	case 0:
	case 1:
		b.WriteByte(' ')
		b.WriteString(results[0])
	default:
		b.WriteString(" (")
		b.WriteString(strings.Join(results, ", "))
		b.WriteByte(')')
	}
	return b.String()
}

func normalizeTypeString(s string) string {
	s = strings.ReplaceAll(s, "interface{}", "any")
	s = strings.ReplaceAll(s, "interface {}", "any")
	s = strings.ReplaceAll(s, "[]uint8", "[]byte")
	return s
}

func isGoBuiltinTypeName(name string) bool {
	return types.Universe.Lookup(name) != nil
}

func scanStdlibDirForInterfaceAssertions(
	dirPath, pkgPath string,
	coveredSignatures, reviewedExclusions map[string]string,
) []string {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		af, parseErr := parser.ParseFile(fset, filepath.Join(dirPath, e.Name()), nil, 0)
		if parseErr != nil {
			continue
		}
		files = append(files, af)
	}
	if len(files) == 0 {
		return nil
	}

	unexportedIfaces := make(map[string]*ast.InterfaceType)
	for _, af := range files {
		for _, decl := range af.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name == nil || ast.IsExported(ts.Name.Name) {
					continue
				}
				if it, isIface := ts.Type.(*ast.InterfaceType); isIface && it.Methods != nil && len(it.Methods.List) > 0 {
					unexportedIfaces[ts.Name.Name] = it
				}
			}
		}
	}

	var unhandled []string
	checkInterface := func(pkgName string, it *ast.InterfaceType, pos token.Pos) {
		if it == nil || it.Methods == nil {
			return
		}
		for _, f := range it.Methods.List {
			ft, isFunc := f.Type.(*ast.FuncType)
			if !isFunc {
				continue
			}
			for _, name := range f.Names {
				if !ast.IsExported(name.Name) {
					continue
				}
				sig := formatASTFuncSignature(pkgName, name.Name, ft)
				if _, ok := coveredSignatures[sig]; ok {
					continue
				}
				if _, ok := reviewedExclusions[pkgPath+":"+name.Name]; ok {
					continue
				}
				p := fset.Position(pos)
				unhandled = append(unhandled, pkgPath+":"+sig+" ("+filepath.Base(p.Filename)+")")
			}
		}
	}

	for _, af := range files {
		pkgName := af.Name.Name
		ast.Inspect(af, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.TypeAssertExpr:
				switch typ := node.Type.(type) {
				case *ast.InterfaceType:
					checkInterface(pkgName, typ, node.Pos())
				case *ast.Ident:
					if it, exists := unexportedIfaces[typ.Name]; exists {
						checkInterface(pkgName, it, node.Pos())
					}
				}
			case *ast.CaseClause:
				for _, expr := range node.List {
					switch typ := expr.(type) {
					case *ast.InterfaceType:
						checkInterface(pkgName, typ, node.Pos())
					case *ast.Ident:
						if it, exists := unexportedIfaces[typ.Name]; exists {
							checkInterface(pkgName, it, node.Pos())
						}
					}
				}
			}
			return true
		})
	}
	return unhandled
}
