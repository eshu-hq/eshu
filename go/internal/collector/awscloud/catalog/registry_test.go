// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// registryEntryRef is one Entry composite literal extracted from the
// registry_entries*.go AST: the Name strings alongside the referenced
// constant identifiers.
type registryEntryRef struct {
	file              string
	serviceName       string
	serviceIdent      string
	resourceTypeName  string
	resourceTypeIdent string
}

// TestRegistryCoversEveryResourceTypeConstant is the #12360 drift gate: the
// registry must reference every ResourceType* constant declared in this
// package exactly once, with a non-empty service that is itself a declared
// Service* constant. A new scanner constant without a registry entry, a
// duplicated entry, or an entry pointing at an undeclared service fails here
// before the catalog endpoint can serve a partial type list.
func TestRegistryCoversEveryResourceTypeConstant(t *testing.T) {
	t.Parallel()

	dir := catalogDir(t)
	declaredServices := map[string]string{}
	declaredTypes := map[string]string{}
	for _, file := range catalogSourceFiles(t, dir) {
		services, types := constDeclarations(t, file)
		for name, value := range services {
			if prev, dup := declaredServices[name]; dup && prev != value {
				t.Fatalf("Service* constant %s declared with conflicting values %q and %q", name, prev, value)
			}
			declaredServices[name] = value
		}
		for name, value := range types {
			if prev, dup := declaredTypes[name]; dup && prev != value {
				t.Fatalf("ResourceType* constant %s declared with conflicting values %q and %q", name, prev, value)
			}
			declaredTypes[name] = value
		}
	}
	if len(declaredTypes) == 0 {
		t.Fatal("no ResourceType* constants found: scanner broken")
	}

	refs := registryEntryRefs(t, dir)
	if len(refs) == 0 {
		t.Fatal("no registry entries found: registry.go must export every (Service*, ResourceType*) pair")
	}

	// Every entry's Name string must match the constant identifier it
	// references, so the human-readable name cannot drift from the
	// compiler-checked reference.
	seen := map[string]string{}
	knownServices := map[string]bool{}
	for name := range declaredServices {
		knownServices[name] = true
	}
	for _, ref := range refs {
		if ref.serviceName != ref.serviceIdent {
			t.Errorf("%s: ServiceName %q does not match referenced constant %q", ref.file, ref.serviceName, ref.serviceIdent)
		}
		if ref.resourceTypeName != ref.resourceTypeIdent {
			t.Errorf("%s: ResourceTypeName %q does not match referenced constant %q", ref.file, ref.resourceTypeName, ref.resourceTypeIdent)
		}
		if !knownServices[ref.serviceIdent] {
			t.Errorf("%s: service %q is not a declared Service* constant", ref.file, ref.serviceIdent)
		}
		if _, dup := seen[ref.resourceTypeIdent]; dup {
			t.Errorf("%s: ResourceType* constant %s registered more than once (first in %s)", ref.file, ref.resourceTypeIdent, seen[ref.resourceTypeIdent])
		} else {
			seen[ref.resourceTypeIdent] = ref.file
		}
		if ref.serviceIdent == "" {
			t.Errorf("%s: entry for %s has an empty service", ref.file, ref.resourceTypeIdent)
		}
	}
	for name := range declaredTypes {
		if _, ok := seen[name]; !ok {
			t.Errorf("ResourceType* constant %s is declared but missing from the registry", name)
		}
	}
}

// TestRegistryValuesAreUnique ensures no two registry entries collapse to the
// same (service, resource_type) value pair at runtime.
func TestRegistryValuesAreUnique(t *testing.T) {
	t.Parallel()

	seen := map[Entry]string{}
	for _, entry := range AllEntries() {
		if entry.Service == "" || entry.ResourceType == "" {
			t.Errorf("registry entry %+v has an empty service or resource type", entry)
		}
		key := Entry{Service: entry.Service, ResourceType: entry.ResourceType}
		if prev, dup := seen[key]; dup {
			t.Errorf("duplicate registry value pair %+v (also via %s)", entry, prev)
		}
		seen[key] = entry.ResourceTypeName
	}
	if len(AllEntries()) == 0 {
		t.Fatal("AllEntries() returned no entries")
	}
}

func catalogDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(file)
}

func catalogSourceFiles(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("glob catalog sources: %v", err)
	}
	var out []string
	for _, file := range matches {
		base := filepath.Base(file)
		if strings.HasSuffix(base, "_test.go") {
			continue
		}
		if strings.HasPrefix(base, "registry") {
			continue
		}
		out = append(out, file)
	}
	return out
}

// constDeclarations returns the Service* and ResourceType* VALUE-spec constant
// names declared in one file with their right-hand-side source text.
func constDeclarations(t *testing.T, file string) (services, types map[string]string) {
	t.Helper()
	services = map[string]string{}
	types = map[string]string{}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	for _, decl := range f.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				var rhs string
				if i < len(vs.Values) {
					rhs = rhsText(vs.Values[i])
				}
				switch {
				case strings.HasPrefix(name.Name, "ResourceType"):
					types[name.Name] = rhs
				case strings.HasPrefix(name.Name, "Service"):
					services[name.Name] = rhs
				}
			}
		}
	}
	return services, types
}

func rhsText(expr ast.Expr) string {
	switch v := expr.(type) {
	case *ast.BasicLit:
		return v.Value
	case *ast.SelectorExpr:
		if ident, ok := v.X.(*ast.Ident); ok {
			return ident.Name + "." + v.Sel.Name
		}
	case *ast.Ident:
		return v.Name
	}
	return ""
}

// registryEntryRefs extracts every Entry composite literal from the
// registry_entries*.go AST.
func registryEntryRefs(t *testing.T, dir string) []registryEntryRef {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "registry_entries*.go"))
	if err != nil {
		t.Fatalf("glob registry entries: %v", err)
	}
	var out []registryEntryRef
	for _, file := range matches {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			fields := map[string]string{}
			idRef := map[string]string{}
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				switch v := kv.Value.(type) {
				case *ast.BasicLit:
					fields[key.Name] = strings.Trim(v.Value, `"`)
				case *ast.SelectorExpr:
					if ident, ok := v.X.(*ast.Ident); ok {
						idRef[key.Name] = ident.Name + "." + v.Sel.Name
					} else {
						idRef[key.Name] = v.Sel.Name
					}
				case *ast.Ident:
					idRef[key.Name] = v.Name
				}
			}
			svcName, hasSvcName := fields["ServiceName"]
			rtName, hasRTName := fields["ResourceTypeName"]
			if !hasSvcName || !hasRTName {
				return true
			}
			svcIdent := idRef["Service"]
			rtIdent := idRef["ResourceType"]
			if i := strings.LastIndex(svcIdent, "."); i >= 0 {
				svcIdent = svcIdent[i+1:]
			}
			if i := strings.LastIndex(rtIdent, "."); i >= 0 {
				rtIdent = rtIdent[i+1:]
			}
			out = append(out, registryEntryRef{
				file:              filepath.Base(file),
				serviceName:       svcName,
				serviceIdent:      svcIdent,
				resourceTypeName:  rtName,
				resourceTypeIdent: rtIdent,
			})
			return true
		})
	}
	return out
}
