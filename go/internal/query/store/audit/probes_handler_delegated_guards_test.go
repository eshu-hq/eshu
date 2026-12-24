// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/askwiring"
	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/query/ask"
	"github.com/eshu-hq/eshu/go/internal/query/toolcatalog"
)

// askImportPath is the package that declares ask.Handler.
const askImportPath = "github.com/eshu-hq/eshu/go/internal/query/ask"

// askHandlerFields are the exported fields ask.Handler may have: the engine
// seam and a logger, neither of which is a store port. A new field could hand
// the handler a store, so it fails the port pin until a ruling classifies it.
var askHandlerFields = []string{"Asker", "Logger"}

// askHandlerBuilderDir is the only directory whose non-test code may build an
// ask.Handler: askwiring.BuildAskHandler, the constructor every probe uses.
const askHandlerBuilderDir = "internal/askwiring"

// delegateToolsWithoutCapability lists, exactly, the read-only MCP tools the
// Ask engine may dispatch that no matrix capability owns. A delegated read
// through one of them is declared by no capability, so this list may only
// shrink: a new orphan tool fails, and an entry that gains an owner or leaves
// toolcatalog.ReadOnlyTools fails as stale. Burning it down means giving each tool a
// capability row whose declaration the audit can check.
var delegateToolsWithoutCapability = []string{
	"get_collector_readiness", "get_entity_content", "get_entity_context", "get_file_content",
	"get_file_lines", "get_freshness_causality", "get_hosted_readiness", "get_index_status",
	"get_ingester_status", "get_operator_control_plane", "get_repository_coverage",
	"get_repository_freshness", "get_repository_stats", "list_collectors", "list_indexed_repositories",
	"list_ingesters", "list_repository_files", "resolve_entity", "search_entity_content",
	"search_php_configuration", "search_registry_bundles",
}

// TestDelegatedProbesDispatchThroughTheRouter drives every delegated probe on
// the real tree, whatever its matrix row declares today, so the BuildAskHandler
// wiring, the inner capture and the router equality are proven before and
// after the row is flipped to [delegated]. It also checks the probe kind of
// every no-store-probed capability.
func TestDelegatedProbesDispatchThroughTheRouter(t *testing.T) {
	declared := declaredStores(t)
	capabilities := map[string]bool{}
	for capability := range declared {
		capabilities[capability] = true
	}
	src := loadSourceRoutes(t, capabilities)
	for _, problem := range delegatedProbeProblems(delegatedProbes(), src.patterns) {
		t.Error(problem)
	}
	for _, problem := range delegatedKindProblems(declared, noStoreCapabilities(), delegatedJoined()) {
		t.Error(problem)
	}
}

// delegatedAllowListProblems reports a [delegated] row that is not
// allow-listed, an entry with no reason, an entry the matrix lacks, an entry
// that declares anything but exactly [delegated] while not waived (a waived
// entry is the documented state before its row is flipped), an entry with no
// delegated answer probe, and an allow-list larger than the ruling granted.
func delegatedAllowListProblems(declared map[string][]string, allow map[string]string,
	answered map[string]bool, waived []string,
) []string {
	var problems []string
	if len(allow) > maxDelegatedCapabilities {
		problems = append(problems, fmt.Sprintf("delegatedCapabilities has %d entries, the ruling granted %d: "+
			"a second delegated capability needs a new arbiter ruling", len(allow), maxDelegatedCapabilities))
	}
	for _, capability := range sortedKeys(declared) {
		if slices.Contains(declared[capability], delegatedToken) {
			if _, ok := allow[capability]; !ok {
				problems = append(problems, fmt.Sprintf("%s declares delegated but is not in delegatedCapabilities", capability))
			}
		}
	}
	for _, capability := range sortedKeys(allow) {
		stores, inMatrix := declared[capability]
		switch {
		case strings.TrimSpace(allow[capability]) == "":
			problems = append(problems, fmt.Sprintf("delegatedCapabilities entry %s states no reason", capability))
		case !inMatrix:
			problems = append(problems, fmt.Sprintf("delegatedCapabilities entry %s is stale: the matrix has no such capability", capability))
		case noStoreToken(stores) != delegatedToken && !slices.Contains(waived, capability):
			problems = append(problems, fmt.Sprintf("delegatedCapabilities entry %s is stale: it declares %v, not [delegated], "+
				"and is not waived", capability, stores))
		}
		if !answered[capability] {
			problems = append(problems, fmt.Sprintf("delegatedCapabilities entry %s has no delegated answer probe", capability))
		}
	}
	return problems
}

// answeredDelegated names the capabilities with at least one delegated
// answer (non-refusal) probe.
func answeredDelegated(probes []delegatedProbe) map[string]bool {
	out := map[string]bool{}
	for _, p := range probes {
		if !p.refusal {
			out[p.capability] = true
		}
	}
	return out
}

// TestDelegatedCapabilitiesAreAllowListed is the allow-list guard.
func TestDelegatedCapabilitiesAreAllowListed(t *testing.T) {
	for _, problem := range delegatedAllowListProblems(declaredStores(t), delegatedCapabilities,
		answeredDelegated(delegatedProbes()), readWaivers(t, "probe-waivers.txt")) {
		t.Error(problem)
	}
}

// structFieldProblems reports an exported field of typ outside want and a
// wanted field typ lacks.
func structFieldProblems(typ reflect.Type, want []string) []string {
	var problems []string
	var got []string
	for i := range typ.NumField() {
		if field := typ.Field(i); field.IsExported() {
			got = append(got, field.Name)
			if !slices.Contains(want, field.Name) {
				problems = append(problems, fmt.Sprintf("%s has exported field %s, which the delegated port pin does not allow", typ, field.Name))
			}
		}
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			problems = append(problems, fmt.Sprintf("%s no longer has field %s; update the delegated port pin", typ, name))
		}
	}
	return problems
}

// handlerLiteralSites returns "path:line" for every composite literal or
// new() of ask.Handler in the given non-test Go sources (path to source),
// resolving the import name each file gives the ask package.
func handlerLiteralSites(sources map[string][]byte) []string {
	var sites []string
	fset := token.NewFileSet()
	for _, path := range sortedKeys(sources) {
		file, err := parser.ParseFile(fset, path, sources[path], parser.SkipObjectResolution)
		if err != nil {
			sites = append(sites, path+": unparseable: "+err.Error())
			continue
		}
		local := file.Name.Name == "ask" && strings.HasSuffix(filepath.ToSlash(filepath.Dir(path)), "internal/query/ask")
		name := ""
		for _, spec := range file.Imports {
			if p, _ := strconv.Unquote(spec.Path.Value); p == askImportPath {
				name = "ask"
				if spec.Name != nil {
					name = spec.Name.Name
				}
			}
		}
		isHandler := func(expr ast.Expr) bool {
			switch e := expr.(type) {
			case *ast.Ident:
				return local && e.Name == "Handler"
			case *ast.SelectorExpr:
				x, ok := e.X.(*ast.Ident)
				return ok && name != "" && x.Name == name && e.Sel.Name == "Handler"
			}
			return false
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit:
				if isHandler(n.Type) {
					sites = append(sites, fmt.Sprintf("%s:%d", path, fset.Position(n.Pos()).Line))
				}
			case *ast.CallExpr:
				if fn, ok := n.Fun.(*ast.Ident); ok && fn.Name == "new" && len(n.Args) == 1 && isHandler(n.Args[0]) {
					sites = append(sites, fmt.Sprintf("%s:%d", path, fset.Position(n.Pos()).Line))
				}
			}
			return true
		})
	}
	return sites
}

// literalSiteProblems reports anything but exactly one ask.Handler site, in
// the askwiring builder.
func literalSiteProblems(sites []string) []string {
	if len(sites) == 1 && strings.Contains(filepath.ToSlash(sites[0]), "/"+askHandlerBuilderDir+"/") {
		return nil
	}
	return []string{fmt.Sprintf("ask.Handler is built at %v; production must build it only in %s (askwiring.BuildAskHandler), "+
		"the constructor the delegated probes use", sites, askHandlerBuilderDir)}
}

// nonTestGoSources reads every non-test Go file under root that mentions the
// ask package path or is in it, so the literal census parses only candidates.
func nonTestGoSources(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		inAsk := strings.HasSuffix(filepath.ToSlash(filepath.Dir(path)), "internal/query/ask")
		if inAsk || bytes.Contains(src, []byte(askImportPath+`"`)) {
			out[path] = src
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

// TestDelegatedPortPin pins what a delegated probe can miss: ask.Handler has
// only the Asker and Logger fields, BuildAskHandler keeps its production
// signature, and production builds an ask.Handler at exactly one site, inside
// BuildAskHandler. The serve_*.go port guard does not see the Ask handler, which
// cmd/core-api and cmd/eshu-local-api build through askwiring.
func TestDelegatedPortPin(t *testing.T) {
	for _, problem := range structFieldProblems(reflect.TypeFor[ask.Handler](), askHandlerFields) {
		t.Error(problem)
	}
	want := reflect.TypeFor[func(func(string) string, http.Handler, string, *slog.Logger) askwiring.HandlerResult]()
	if got := reflect.TypeOf(askwiring.BuildAskHandler); got != want {
		t.Errorf("askwiring.BuildAskHandler is %v, want %v: update the delegated probes and this pin together", got, want)
	}
	for _, problem := range literalSiteProblems(handlerLiteralSites(nonTestGoSources(t, filepath.Join(repoRoot(t), "go")))) {
		t.Error(problem)
	}
}

// delegatedPortPinned names the handler types the delegated port pin covers in
// place of the serve_*.go port guard (TestHandlerProbesWireEveryProductionPort).
var delegatedPortPinned = map[reflect.Type]bool{reflect.TypeFor[ask.Handler](): true}

// reachProblems reports a read-only tool (other than ask) with no owning
// capability that is not listed, and a listed tool that has an owner or is no
// longer a read-only tool.
func reachProblems(tools []string, owned map[string]bool, listed []string) []string {
	var problems []string
	for _, tool := range tools {
		if tool != "ask" && !owned[tool] && !slices.Contains(listed, tool) {
			problems = append(problems, fmt.Sprintf("read-only tool %s has no owning matrix capability: the Ask engine can "+
				"dispatch it, so give it a capability row (delegateToolsWithoutCapability may only shrink)", tool))
		}
	}
	for _, tool := range listed {
		if owned[tool] || !slices.Contains(tools, tool) {
			problems = append(problems, fmt.Sprintf("delegateToolsWithoutCapability entry %s is stale: drop it", tool))
		}
	}
	sort.Strings(problems)
	return problems
}

// TestDelegatedReachIsOwned is the reach pin: every tool the Ask engine can
// dispatch (toolcatalog.ReadOnlyTools minus ask) has an owning capability whose
// declaration answers for that inner read, or sits in the shrink-only orphan
// list. An owner's declaration is audited only once that capability is probed
// (capability_catalog.list, owner of the scripted get_capability_catalog call,
// is still waived). The pin assumes the engine dispatches only the tools it is
// offered; the engine does not check a provider's tool name against that set
// yet, which PR #11844 (#11840) fixes. Until then a tool outside
// toolcatalog.ReadOnlyTools still fails at the router, which knows only those tools.
func TestDelegatedReachIsOwned(t *testing.T) {
	matrix, err := capabilitycatalog.LoadMatrix(filepath.Join(repoRoot(t), "specs"))
	if err != nil {
		t.Fatalf("LoadMatrix: %v", err)
	}
	owned := map[string]bool{}
	for _, capability := range matrix.Capabilities {
		for _, tool := range capability.Tools {
			owned[tool] = true
		}
	}
	var tools []string
	for _, tool := range toolcatalog.ReadOnlyTools() {
		tools = append(tools, tool.Name)
	}
	for _, problem := range reachProblems(tools, owned, delegateToolsWithoutCapability) {
		t.Error(problem)
	}
}
