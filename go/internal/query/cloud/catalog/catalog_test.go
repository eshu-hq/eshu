// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// cloudflareFactValues resolves the cloud.*FactKind selectors named in
// node_rows.go *NodeRow builders to their compiler-checked values. A new
// Cloudflare fact kind cannot sneak past this map: the AST scan below fails
// on any selector missing here, forcing the catalog update.
var cloudflareFactValues = map[string]string{
	"CloudflareZoneFactKind":            cloud.CloudflareZoneFactKind,
	"CloudflareDNSRecordFactKind":       cloud.CloudflareDNSRecordFactKind,
	"CloudflareWAFRulesetFactKind":      cloud.CloudflareWAFRulesetFactKind,
	"CloudflareZeroTrustTunnelFactKind": cloud.CloudflareZeroTrustTunnelFactKind,
	"CloudflareAccessAppFactKind":       cloud.CloudflareAccessAppFactKind,
	"CloudflareLogpushJobFactKind":      cloud.CloudflareLogpushJobFactKind,
}

// nodeRowBuilder is one *NodeRow builder in reducer/cloudflare/node_rows.go:
// the projected resource type and its service_kind.
type nodeRowBuilder struct {
	funcName     string
	resourceType string
	serviceKind  string
}

// TestCloudflareCatalogMatchesNodeRowBuilders is the #12360 Cloudflare drift
// gate: every *NodeRow builder in reducer/cloudflare/node_rows.go must have
// a matching catalog entry with the same service_kind, and every catalog
// Cloudflare entry must trace to a builder. A 7th builder fails here until
// the catalog gains an entry.
func TestCloudflareCatalogMatchesNodeRowBuilders(t *testing.T) {
	t.Parallel()

	builders := nodeRowBuilders(t)
	if len(builders) == 0 {
		t.Fatal("no *NodeRow builders found in reducer/cloudflare/node_rows.go")
	}
	entries := map[string]string{}
	for _, entry := range AllEntries() {
		if entry.Provider != ProviderCloudflare {
			continue
		}
		if entry.ServiceKind == "" || entry.ResourceType == "" {
			t.Errorf("cloudflare catalog entry %+v has an empty service_kind or resource_type", entry)
		}
		if prev, dup := entries[entry.ResourceType]; dup {
			t.Errorf("duplicate cloudflare catalog entry for %q (service_kinds %q and %q)", entry.ResourceType, prev, entry.ServiceKind)
		}
		entries[entry.ResourceType] = entry.ServiceKind
	}
	for _, builder := range builders {
		got, ok := entries[builder.resourceType]
		if !ok {
			t.Errorf("node_rows.go %s projects resource_type %q with no catalog entry", builder.funcName, builder.resourceType)
			continue
		}
		if got != builder.serviceKind {
			t.Errorf("node_rows.go %s service_kind = %q, catalog has %q", builder.funcName, builder.serviceKind, got)
		}
	}
	for resourceType := range entries {
		found := false
		for _, builder := range builders {
			if builder.resourceType == resourceType {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("catalog cloudflare entry %q has no *NodeRow builder in node_rows.go", resourceType)
		}
	}
}

// TestCatalogOrderingAndProviders pins the deterministic canonical sort
// order (provider, service_kind, resource_type) and the closed provider set.
func TestCatalogOrderingAndProviders(t *testing.T) {
	t.Parallel()

	entries := AllEntries()
	if len(entries) == 0 {
		t.Fatal("AllEntries() returned no entries")
	}
	for _, entry := range entries {
		if entry.Provider != ProviderAWS && entry.Provider != ProviderCloudflare {
			t.Errorf("entry %+v has an unknown provider", entry)
		}
		if entry.ServiceKind == "" || entry.ResourceType == "" {
			t.Errorf("entry %+v has an empty service_kind or resource_type", entry)
		}
	}
	sorted := append([]Entry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Provider != sorted[j].Provider {
			return sorted[i].Provider < sorted[j].Provider
		}
		if sorted[i].ServiceKind != sorted[j].ServiceKind {
			return sorted[i].ServiceKind < sorted[j].ServiceKind
		}
		return sorted[i].ResourceType < sorted[j].ResourceType
	})
	for i := range entries {
		if entries[i] != sorted[i] {
			t.Fatalf("AllEntries()[%d] = %+v, want sorted order %+v", i, entries[i], sorted[i])
		}
	}
}

// Exact-set golden pin for the AWS half of AllEntries() (aws_snapshot_a.go +
// aws_snapshot_b.go). Update intentionally when syncing the canonical AWS
// resource-type catalog from the eshu-collector-aws-cloud satellite.
const (
	wantAWSCatalogEntryCount  = 493
	wantAWSCatalogEntrySHA256 = "d5493f8ab89c33860af267106704e8b2d83855251d6df27f810554ee744e49ac"
)

// TestAWSCatalogSnapshotExactSet pins the exact count, uniqueness, and
// canonical SHA-256 digest of the AWS (service_kind, resource_type) snapshot
// so adding, dropping, or mutating any single entry fails loudly.
func TestAWSCatalogSnapshotExactSet(t *testing.T) {
	t.Parallel()

	type key struct {
		serviceKind  string
		resourceType string
	}

	var awsEntries []Entry
	seen := make(map[key]struct{})
	h := sha256.New()
	for _, entry := range AllEntries() {
		if entry.Provider != ProviderAWS {
			continue
		}
		k := key{serviceKind: entry.ServiceKind, resourceType: entry.ResourceType}
		if _, dup := seen[k]; dup {
			t.Fatalf("duplicate AWS catalog entry (%q, %q)", entry.ServiceKind, entry.ResourceType)
		}
		seen[k] = struct{}{}
		awsEntries = append(awsEntries, entry)
		_, _ = h.Write([]byte(entry.ServiceKind))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(entry.ResourceType))
		_, _ = h.Write([]byte{'\n'})
	}

	if got := len(awsEntries); got != wantAWSCatalogEntryCount {
		t.Errorf("AWS catalog entry count = %d, want %d", got, wantAWSCatalogEntryCount)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantAWSCatalogEntrySHA256 {
		t.Errorf("AWS catalog exact-set SHA-256 = %s, want %s", got, wantAWSCatalogEntrySHA256)
	}
}

// nodeRowBuilders AST-scans reducer/cloudflare/node_rows.go for *NodeRow
// builder functions and extracts the (resource_type, service_kind) pair each
// passes to baseCloudflareNodeRow.
func nodeRowBuilders(t *testing.T) []nodeRowBuilder {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	target := filepath.Join(filepath.Dir(file), "..", "..", "..", "reducer", "cloudflare", "node_rows.go")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, target, nil, 0)
	if err != nil {
		t.Fatalf("parse node_rows.go: %v", err)
	}
	var out []nodeRowBuilder
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !strings.HasSuffix(fn.Name.Name, "NodeRow") {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			ident, ok := call.Fun.(*ast.Ident)
			if !ok || ident.Name != "baseCloudflareNodeRow" {
				return true
			}
			if len(call.Args) < 8 {
				t.Fatalf("%s: baseCloudflareNodeRow call has %d args, want >= 8", fn.Name.Name, len(call.Args))
			}
			resourceType := selectorAttr(t, fn.Name.Name, call.Args[3])
			value, ok := cloudflareFactValues[resourceType]
			if !ok {
				t.Fatalf("%s: resource_type selector cloud.%s has no compiler-checked entry in cloudflareFactValues", fn.Name.Name, resourceType)
			}
			serviceKind, ok := call.Args[7].(*ast.BasicLit)
			if !ok {
				t.Fatalf("%s: service_kind argument is not a string literal", fn.Name.Name)
			}
			out = append(out, nodeRowBuilder{
				funcName:     fn.Name.Name,
				resourceType: value,
				serviceKind:  strings.Trim(serviceKind.Value, `"`),
			})
			return false
		})
	}
	return out
}

func selectorAttr(t *testing.T, funcName string, expr ast.Expr) string {
	t.Helper()
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		t.Fatalf("%s: resource_type argument is not a package selector", funcName)
	}
	return sel.Sel.Name
}
