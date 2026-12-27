// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// TestStdlibAnonymousAndUnexportedInterfaceDriftGuard proves B-P2:
// scans $(go env GOROOT)/src (excluding tests, testdata, cmd, vendor, internal,
// runtime, syscall) for anonymous interface type assertions/cases and
// unexported named interfaces with exported methods used in type assertions.
// Every discovered method signature must either be covered by our synthesized
// stdlib interfaces / error-type rule or explicitly reviewed in the exclusion
// table below so a future Go toolchain bump cannot silently reopen false dead
// code positives.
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

	coveredMethods := map[string]string{
		"Unwrap":               "error-type rule + net/http rwUnwrapper",
		"Is":                   "error-type rule (errors.Is)",
		"As":                   "error-type rule (errors.As)",
		"Timeout":              "error-type rule (os/net/io/fs timeout)",
		"Temporary":            "error-type rule (net/url temporary)",
		"String":               "synthesized fmt.Stringer",
		"GoString":             "synthesized fmt.GoStringer",
		"MarshalText":          "synthesized encoding.TextMarshaler",
		"UnmarshalText":        "synthesized encoding.TextUnmarshaler",
		"MarshalBinary":        "synthesized encoding.BinaryMarshaler",
		"UnmarshalBinary":      "synthesized encoding.BinaryUnmarshaler",
		"MarshalJSON":          "synthesized encoding/json.Marshaler",
		"UnmarshalJSON":        "synthesized encoding/json.Unmarshaler",
		"GobEncode":            "synthesized encoding/gob.GobEncoder",
		"GobDecode":            "synthesized encoding/gob.GobDecoder",
		"IsZero":               "synthesized encoding/json isZeroer",
		"IsBoolFlag":           "synthesized flag boolFlag",
		"CloseWrite":           "synthesized net closeWriter",
		"CloseIdleConnections": "synthesized net/http closeIdler",
		"FlushError":           "synthesized net/http FlushError",
		"SetReadDeadline":      "synthesized net/http SetReadDeadline",
		"SetWriteDeadline":     "synthesized net/http SetWriteDeadline",
		"EnableFullDuplex":     "synthesized net/http EnableFullDuplex",
	}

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
			unhandled = append(unhandled, scanStdlibDirForInterfaceAssertions(p, filepath.ToSlash(rel), coveredMethods, reviewedExclusions)...)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk GOROOT/src: %v", err)
	}

	sort.Strings(unhandled)
	unhandled = slices.Compact(unhandled)
	if len(unhandled) > 0 {
		t.Fatalf("discovered unreviewed stdlib anonymous/unexported interface assertions in GOROOT/src:\n%s\nAdd each to synthesizedStdlibInterfaces or reviewedExclusions.", strings.Join(unhandled, "\n"))
	}
}

func scanStdlibDirForInterfaceAssertions(
	dirPath, pkgPath string,
	coveredMethods, reviewedExclusions map[string]string,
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
	checkInterface := func(it *ast.InterfaceType, pos token.Pos) {
		if it == nil || it.Methods == nil {
			return
		}
		for _, f := range it.Methods.List {
			if _, isFunc := f.Type.(*ast.FuncType); !isFunc {
				continue
			}
			for _, name := range f.Names {
				if !ast.IsExported(name.Name) {
					continue
				}
				if _, ok := coveredMethods[name.Name]; ok {
					continue
				}
				if _, ok := reviewedExclusions[pkgPath+":"+name.Name]; ok {
					continue
				}
				p := fset.Position(pos)
				unhandled = append(unhandled, pkgPath+":"+name.Name+" ("+filepath.Base(p.Filename)+")")
			}
		}
	}

	for _, af := range files {
		ast.Inspect(af, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.TypeAssertExpr:
				switch typ := node.Type.(type) {
				case *ast.InterfaceType:
					checkInterface(typ, node.Pos())
				case *ast.Ident:
					if it, exists := unexportedIfaces[typ.Name]; exists {
						checkInterface(it, node.Pos())
					}
				}
			case *ast.CaseClause:
				for _, expr := range node.List {
					switch typ := expr.(type) {
					case *ast.InterfaceType:
						checkInterface(typ, node.Pos())
					case *ast.Ident:
						if it, exists := unexportedIfaces[typ.Name]; exists {
							checkInterface(it, node.Pos())
						}
					}
				}
			}
			return true
		})
	}
	return unhandled
}
