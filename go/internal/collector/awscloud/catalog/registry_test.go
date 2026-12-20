// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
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

// excludedResourceTypes are constants no scanner emits as a
// ResourceObservation (relationship TargetType only; IAMGroup is unused
// under ../service), so they must not be registered. Values pin the constant.
var excludedResourceTypes = map[string]string{
	"ResourceTypeGeneric":                ResourceTypeGeneric,
	"ResourceTypeEC2LaunchTemplate":      ResourceTypeEC2LaunchTemplate,
	"ResourceTypeFirehoseHTTPEndpoint":   ResourceTypeFirehoseHTTPEndpoint,
	"ResourceTypeSplunkEndpoint":         ResourceTypeSplunkEndpoint,
	"ResourceTypeIAMPrincipal":           ResourceTypeIAMPrincipal,
	"ResourceTypeXRayServiceCorrelation": ResourceTypeXRayServiceCorrelation,
	"ResourceTypeIAMGroup":               ResourceTypeIAMGroup,
}

// TestRegistryCoversEveryResourceTypeConstant is the #12360 drift gate: every
// declared ResourceType* constant must be registered under a declared
// Service* (or listed in excludedResourceTypes), and no (Service*,
// ResourceType*) pair may repeat. A ResourceType* may pair with several
// services when several scanners emit it (API Gateway v1 and v2 both emit
// Stage and DomainName), so uniqueness keys on the pair, not the type.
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
	covered := map[string]bool{}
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
		pair := ref.serviceIdent + "\x00" + ref.resourceTypeIdent
		if _, dup := seen[pair]; dup {
			t.Errorf("%s: pair (%s, %s) registered more than once (first in %s)", ref.file, ref.serviceIdent, ref.resourceTypeIdent, seen[pair])
		} else {
			seen[pair] = ref.file
		}
		covered[ref.resourceTypeIdent] = true
		if _, excluded := excludedResourceTypes[ref.resourceTypeIdent]; excluded {
			t.Errorf("%s: %s is target-only (excludedResourceTypes) and must not be registered", ref.file, ref.resourceTypeIdent)
		}
		if ref.serviceIdent == "" {
			t.Errorf("%s: entry for %s has an empty service", ref.file, ref.resourceTypeIdent)
		}
	}
	for name := range declaredTypes {
		if _, excluded := excludedResourceTypes[name]; !covered[name] && !excluded {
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

// TestRegistryCoversEveryEmittedResourceType AST-scans ../service for
// `ResourceType: catalog.ResourceType*` emissions (plus string-parameter
// builders like Proton's templateObservation) against AllEntries().
func TestRegistryCoversEveryEmittedResourceType(t *testing.T) {
	t.Parallel()
	registered := map[string]bool{}
	for _, entry := range AllEntries() {
		registered[entry.ServiceName+"\x00"+entry.ResourceTypeName] = true
	}
	emitted := emittedServicePairs(t, filepath.Join(catalogDir(t), "..", "service"))
	if len(emitted) < 400 {
		t.Fatalf("only %d emitted (Service*, ResourceType*) pairs under ../service: scanner broken", len(emitted))
	}
	for key, where := range emitted {
		if !registered[key] {
			service, resourceType, _ := strings.Cut(key, "\x00")
			t.Errorf("emitted pair (%s, %s) at %s is missing from AllEntries()", service, resourceType, where)
		}
	}
}

// parsedServiceFile is one service file plus its catalog import local name.
type parsedServiceFile struct {
	path, pkg string
	parsed    *ast.File
}

// emittedServicePairs returns every emitted pair under root by first file.
func emittedServicePairs(t *testing.T, root string) map[string]string {
	t.Helper()
	byDir := map[string][]parsedServiceFile{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		parsed, perr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", path, perr)
		}
		byDir[filepath.Dir(path)] = append(byDir[filepath.Dir(path)], parsedServiceFile{path, catalogImportName(parsed), parsed})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	out := map[string]string{}
	for dir, files := range byDir {
		types := map[string]string{}
		passThrough := passThroughResourceTypeParams(files)
		record := func(name string, ok bool, where string) {
			if _, seen := types[name]; ok && !seen {
				types[name] = where
			}
		}
		for _, file := range files {
			if file.pkg == "" {
				continue
			}
			ast.Inspect(file.parsed, func(node ast.Node) bool {
				switch typed := node.(type) {
				case *ast.CompositeLit:
					name, ok := catalogSelector(resourceTypeValue(typed), file.pkg, "ResourceType")
					record(name, ok, file.path)
				case *ast.CallExpr:
					if ident, ok := typed.Fun.(*ast.Ident); ok {
						if index, known := passThrough[ident.Name]; known && index < len(typed.Args) {
							name, isType := catalogSelector(typed.Args[index], file.pkg, "ResourceType")
							record(name, isType, file.path)
						}
					}
				}
				return true
			})
		}
		if len(types) == 0 {
			continue
		}
		service := canonicalService(t, dir, files)
		if service == "" {
			t.Errorf("%s emits resource types but has no unambiguous canonical ServiceKind", dir)
			continue
		}
		for name, where := range types {
			if _, seen := out[service+"\x00"+name]; !seen {
				out[service+"\x00"+name] = where
			}
		}
	}
	return out
}

func catalogImportName(file *ast.File) string {
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) == "github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog" {
			if imp.Name != nil && imp.Name.Name != "." && imp.Name.Name != "_" {
				return imp.Name.Name
			}
			return "catalog"
		}
	}
	return ""
}

// catalogSelector returns the constant name when expr is `pkg.<prefix>*`.
func catalogSelector(expr ast.Expr, pkg, prefix string) (string, bool) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	ident, ok := sel.X.(*ast.Ident)
	return sel.Sel.Name, ok && ident.Name == pkg && strings.HasPrefix(sel.Sel.Name, prefix)
}

// canonicalService resolves a directory's Service* stamp or dominant ref.
func canonicalService(t *testing.T, dir string, files []parsedServiceFile) string {
	t.Helper()
	canonical, counts := map[string]bool{}, map[string]int{}
	for _, file := range files {
		if file.pkg == "" {
			continue
		}
		ast.Inspect(file.parsed, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.AssignStmt:
				for i, lhs := range typed.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "ServiceKind" && i < len(typed.Rhs) {
						if name, ok := catalogSelector(typed.Rhs[i], file.pkg, "Service"); ok {
							canonical[name] = true
						}
					}
				}
			case *ast.SelectorExpr:
				if name, ok := catalogSelector(typed, file.pkg, "Service"); ok {
					counts[name]++
				}
			}
			return true
		})
	}
	if len(canonical) == 1 {
		for name := range canonical {
			return name
		}
	}
	if len(canonical) > 1 {
		t.Errorf("%s canonicalizes ServiceKind to %d services: cannot attribute emissions", dir, len(canonical))
		return ""
	}
	best, bestCount, tie := "", 0, false
	for name, count := range counts {
		if count > bestCount {
			best, bestCount, tie = name, count, false
		} else if count == bestCount {
			tie = true
		}
	}
	if tie {
		return ""
	}
	return best
}

// resourceTypeValue returns lit's `ResourceType:` value expression, or nil.
func resourceTypeValue(lit *ast.CompositeLit) ast.Expr {
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "ResourceType" {
			return kv.Value
		}
	}
	return nil
}

// passThroughResourceTypeParams maps builder name to its ResourceType param.
func passThroughResourceTypeParams(files []parsedServiceFile) map[string]int {
	out := map[string]int{}
	for _, file := range files {
		for _, decl := range file.parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Type.Params == nil {
				continue
			}
			params := []string{}
			for _, field := range fn.Type.Params.List {
				if len(field.Names) == 0 {
					params = append(params, "")
				}
				for _, name := range field.Names {
					params = append(params, name.Name)
				}
			}
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				if lit, ok := node.(*ast.CompositeLit); ok {
					if ident, ok := resourceTypeValue(lit).(*ast.Ident); ok {
						for i, param := range params {
							if param != "" && param == ident.Name {
								out[fn.Name.Name] = i
							}
						}
					}
				}
				return true
			})
		}
	}
	return out
}
