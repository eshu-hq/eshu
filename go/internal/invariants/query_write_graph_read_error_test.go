// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	queryContractImportPath           = "github.com/eshu-hq/eshu/go/internal/query/querycontract"
	codeTopicParallelImportPath       = "github.com/eshu-hq/eshu/go/internal/query/codetopicparallel"
	tracingWriteGraphReadErrorWrapper = "go/internal/query/tracing/server_failure.go"
	writeGraphReadErrorSymbol         = "WriteGraphReadError"
	queryRootMigratedPackage          = "go/internal/query"
	codeQueryMigratedPackagePrefix    = "go/internal/query/codequery"
	impactMigratedPackagePrefix       = "go/internal/query/impact"
)

// allowedQueryContractWriteGraphReadErrorCalls is the shrink-only allowlist of
// non-test Go files still calling querycontract.WriteGraphReadError directly,
// keyed by repository-relative path with per-file call ceilings (#12136).
// Migrated packages (go/internal/query, codequery, impact) must stay at 0;
// sibling callers must migrate to tracing.WriteGraphReadError and lower or
// delete their ceiling entry here.
var allowedQueryContractWriteGraphReadErrorCalls = map[string]int{
	"go/internal/query/admin/facts.go":                                                   1,
	"go/internal/query/admin/identity/audit.go":                                          2,
	"go/internal/query/admin/retirement/handler.go":                                      1,
	"go/internal/query/admin/server_failure.go":                                          2,
	"go/internal/query/cicd/handler_tracing.go":                                          1,
	"go/internal/query/codeowners/ownership.go":                                          2,
	"go/internal/query/compare/failure.go":                                               1,
	"go/internal/query/contentread/content_handler.go":                                   4,
	"go/internal/query/contentread/php_config.go":                                        1,
	"go/internal/query/contentread/selector_error.go":                                    1,
	"go/internal/query/contentread/unscoped_search.go":                                   2,
	"go/internal/query/dependency/handler.go":                                            1,
	"go/internal/query/entity/context_handler.go":                                        1,
	"go/internal/query/entity/failure.go":                                                1,
	"go/internal/query/entity/handler.go":                                                1,
	"go/internal/query/entity/resolve_namefirst.go":                                      2,
	"go/internal/query/entity/resolve_workload.go":                                       1,
	"go/internal/query/entity/service_api_surface_endpoints.go":                          1,
	"go/internal/query/entity/service_context_handler.go":                                2,
	"go/internal/query/entity/service_downstream_consumers.go":                           1,
	"go/internal/query/entity/service_investigation.go":                                  2,
	"go/internal/query/entity/workload_handlers.go":                                      2,
	"go/internal/query/evidence/bundle_live.go":                                          1,
	"go/internal/query/evidence/http_error.go":                                           1,
	"go/internal/query/freshness/handler_tracing.go":                                     1,
	"go/internal/query/iac/handler.go":                                                   1,
	"go/internal/query/iac/handler_tracing.go":                                           1,
	"go/internal/query/iac/replatforming_selectors_handler.go":                           1,
	"go/internal/query/incident/handler.go":                                              1,
	"go/internal/query/kubernetes/handler.go":                                            1,
	"go/internal/query/language/handler.go":                                              4,
	"go/internal/query/metrics/handler.go":                                               1,
	"go/internal/query/observability/coverage/handler.go":                                1,
	"go/internal/query/package/registry/handler_tracing.go":                              1,
	"go/internal/query/repository/failure.go":                                            2,
	"go/internal/query/repository/selectors.go":                                          3,
	"go/internal/query/repository/stats.go":                                              2,
	"go/internal/query/runtime/declaration/handler.go":                                   2,
	"go/internal/query/secrets/handler_tracing.go":                                       1,
	"go/internal/query/selector/selector.go":                                             1,
	"go/internal/query/service/catalog.go":                                               1,
	"go/internal/query/supply/chain/catalog_handler.go":                                  1,
	"go/internal/query/supply/chain/container_image_identity_aggregates_handler.go":      2,
	"go/internal/query/supply/chain/container_images.go":                                 1,
	"go/internal/query/supply/chain/evidence_handler.go":                                 1,
	"go/internal/query/supply/chain/explain_handler.go":                                  1,
	"go/internal/query/supply/chain/findings_aggregates_handler.go":                      2,
	"go/internal/query/supply/chain/findings_grouped_inventory_handler.go":               1,
	"go/internal/query/supply/chain/findings_handler.go":                                 4,
	"go/internal/query/supply/chain/investigation_packet_api.go":                         1,
	"go/internal/query/supply/chain/repository_selector.go":                              3,
	"go/internal/query/supply/chain/sbom_attachments.go":                                 1,
	"go/internal/query/supply/chain/sbom_attestation_attachment_aggregates_handler.go":   2,
	"go/internal/query/supply/chain/security_alert_reconciliation_aggregates_handler.go": 2,
	"go/internal/query/supply/chain/security_alerts.go":                                  1,
	"go/internal/query/supply/chain/vulnerability_detail_handler.go":                     1,
	"go/internal/query/terraform/drift/handler_tracing.go":                               1,
	"go/internal/query/workitem/handler.go":                                              1,
}

// pinnedSnapshotExportSeamFiles pins the exact non-test Go files under go/
// that declare, implement, or reference the snapshot-export producer and its
// codequery/impact caller seams (#7957, #12136).
var pinnedSnapshotExportSeamFiles = map[string]map[string]bool{
	"BeginReadOnlySnapshotSet": {
		"go/internal/query/codetopicparallel/reader.go": true,
		"go/internal/runtime/postgres/read_store.go":    true,
		"go/internal/storage/postgres/db/read.go":       true,
	},
	"InvestigateCodeTopic": {
		"go/internal/query/codequery/code_content_investigation_read_admission.go": true,
		"go/internal/query/codequery/topic.go":                                     true,
		"go/internal/query/content_reader_code_topic.go":                           true,
		"go/internal/query/family_impact_change_surface_code.go":                   true,
		"go/internal/query/impact/read_admission.go":                               true,
	},
	"FetchCodeSurface": {
		"go/internal/query/family_impact_change_surface_code.go":   true,
		"go/internal/query/impact/change_surface_investigation.go": true,
		"go/internal/query/impact/handler.go":                      true,
		"go/internal/query/impact/prechange.go":                    true,
	},
	"ErrSnapshotExportUnqualified": {
		"go/internal/query/content_reader_code_topic.go":          true,
		"go/internal/query/querycontract/graphreaderr.go":         true,
		"go/internal/runtime/postgres/snapshot_export_refusal.go": true,
		"go/internal/runtime/postgres/status_reader.go":           true,
		"go/internal/storage/postgres/db/read.go":                 true,
	},
}

func isMigratedWriteGraphReadErrorFile(repoRel string) bool {
	dir := path.Dir(repoRel)
	return dir == queryRootMigratedPackage || hasAnyTreePrefix(dir, codeQueryMigratedPackagePrefix, impactMigratedPackagePrefix)
}

func queryContractImportBindings(parsed *ast.File) (idents []string, dotImport bool, err error) {
	for _, spec := range parsed.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, false, err
		}
		if imp != queryContractImportPath {
			continue
		}
		switch {
		case spec.Name == nil:
			idents = append(idents, "querycontract")
		case spec.Name.Name == ".":
			dotImport = true
		case spec.Name.Name != "_":
			idents = append(idents, spec.Name.Name)
		}
	}
	return idents, dotImport, nil
}

func countQueryContractWriteGraphReadErrorRefs(parsed *ast.File) (int, error) {
	idents, dotImport, err := queryContractImportBindings(parsed)
	if err != nil {
		return 0, err
	}
	if len(idents) == 0 && !dotImport {
		return 0, nil
	}
	count := 0
	skipIdents := map[*ast.Ident]bool{}
	ast.Inspect(parsed, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			skipIdents[node.Sel] = true
			if ident, ok := node.X.(*ast.Ident); ok && node.Sel.Name == writeGraphReadErrorSymbol && slices.Contains(idents, ident.Name) {
				count++
			}
		case *ast.Field:
			for _, name := range node.Names {
				skipIdents[name] = true
			}
		case *ast.KeyValueExpr:
			if ident, ok := node.Key.(*ast.Ident); ok {
				skipIdents[ident] = true
			}
		case *ast.Ident:
			if dotImport && !skipIdents[node] && node.Name == writeGraphReadErrorSymbol {
				count++
			}
		}
		return true
	})
	return count, nil
}

// queryWriteGraphReadErrorProblems enforces the shrink-only allowlist of
// non-test querycontract.WriteGraphReadError references across <root>/go and
// <root>/sdk, keeping tracing.WriteGraphReadError's own wrapper at 1 call and
// migrated query/codequery/impact packages at 0.
func queryWriteGraphReadErrorProblems(root, wrapperFile string, allowed map[string]int) ([]string, error) {
	files, err := walkGoFilesIn(root, "go", "sdk")
	if err != nil {
		return nil, err
	}
	measured := map[string]int{}
	needle := []byte(writeGraphReadErrorSymbol)
	for _, f := range files {
		if strings.HasSuffix(f.repoRel, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f.disk)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.repoRel, err)
		}
		if !bytes.Contains(raw, needle) {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, f.disk, raw, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", f.repoRel, err)
		}
		count, err := countQueryContractWriteGraphReadErrorRefs(parsed)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.repoRel, err)
		}
		if count > 0 {
			measured[f.repoRel] = count
		}
	}

	var found []string
	if wrapperFile != "" && measured[wrapperFile] != 1 {
		found = append(found, fmt.Sprintf("%s has %d querycontract.WriteGraphReadError references, want exactly 1", wrapperFile, measured[wrapperFile]))
	}
	for _, file := range slices.Sorted(maps.Keys(measured)) {
		if file == wrapperFile {
			continue
		}
		count := measured[file]
		if isMigratedWriteGraphReadErrorFile(file) {
			found = append(found, fmt.Sprintf("%s has %d querycontract.WriteGraphReadError reference(s); migrated query/codequery/impact packages must use tracing.WriteGraphReadError", file, count))
			continue
		}
		ceiling, ok := allowed[file]
		if !ok {
			found = append(found, fmt.Sprintf("%s has %d querycontract.WriteGraphReadError reference(s) outside the shrink-only allowlist; use tracing.WriteGraphReadError", file, count))
			continue
		}
		if count > ceiling {
			found = append(found, fmt.Sprintf("%s has %d querycontract.WriteGraphReadError references, exceeds ceiling %d; use tracing.WriteGraphReadError", file, count, ceiling))
		}
	}
	for _, file := range slices.Sorted(maps.Keys(allowed)) {
		ceiling := allowed[file]
		if file == wrapperFile || isMigratedWriteGraphReadErrorFile(file) {
			found = append(found, fmt.Sprintf("%s must not appear in allowedQueryContractWriteGraphReadErrorCalls", file))
			continue
		}
		if ceiling <= 0 {
			found = append(found, fmt.Sprintf("%s has non-positive ceiling %d in allowedQueryContractWriteGraphReadErrorCalls", file, ceiling))
			continue
		}
		count := measured[file]
		switch {
		case count == 0:
			found = append(found, fmt.Sprintf("%s has 0 querycontract.WriteGraphReadError references (ceiling %d); remove it from allowedQueryContractWriteGraphReadErrorCalls to ratchet down", file, ceiling))
		case count < ceiling:
			found = append(found, fmt.Sprintf("%s has %d querycontract.WriteGraphReadError references below ceiling %d; lower its ceiling in allowedQueryContractWriteGraphReadErrorCalls to ratchet down", file, count, ceiling))
		}
	}
	slices.Sort(found)
	return found, nil
}

// snapshotExportSeamProblems pins every non-test Go file under <root>/go that
// declares or references any snapshot-export producer/seam symbol and forbids
// any package with an allowlisted querycontract.WriteGraphReadError file from
// importing codetopicparallel or referencing those seam symbols.
func snapshotExportSeamProblems(root string, pinned map[string]map[string]bool, allowlistedFiles map[string]int) ([]string, error) {
	files, err := walkGoFilesIn(root, "go")
	if err != nil {
		return nil, err
	}
	allowlistedPkgs := map[string]bool{}
	for file := range allowlistedFiles {
		allowlistedPkgs[path.Dir(file)] = true
	}

	symbols := slices.Sorted(maps.Keys(pinned))
	needles := make([][]byte, 0, len(symbols)+1)
	needles = append(needles, []byte("codetopicparallel"))
	for _, sym := range symbols {
		needles = append(needles, []byte(sym))
	}

	seen := map[string]map[string]int{}
	for _, sym := range symbols {
		seen[sym] = map[string]int{}
	}

	var found []string
	for _, f := range files {
		if strings.HasSuffix(f.repoRel, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f.disk)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.repoRel, err)
		}
		if !slices.ContainsFunc(needles, func(n []byte) bool { return bytes.Contains(raw, n) }) {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, f.disk, raw, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", f.repoRel, err)
		}
		pkgDir := path.Dir(f.repoRel)
		if allowlistedPkgs[pkgDir] {
			for _, spec := range parsed.Imports {
				imp, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", f.repoRel, err)
				}
				if imp == codeTopicParallelImportPath || strings.HasPrefix(imp, codeTopicParallelImportPath+"/") {
					found = append(found, fmt.Sprintf("%s:%d imports %s in package %s which still calls querycontract.WriteGraphReadError; migrate the package to tracing.WriteGraphReadError first",
						f.repoRel, fset.Position(spec.Pos()).Line, imp, pkgDir))
				}
			}
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			ident, ok := n.(*ast.Ident)
			if !ok || pinned[ident.Name] == nil {
				return true
			}
			line := fset.Position(ident.Pos()).Line
			if prev, exists := seen[ident.Name][f.repoRel]; !exists || line < prev {
				seen[ident.Name][f.repoRel] = line
			}
			return true
		})
	}

	for _, sym := range symbols {
		allowed := pinned[sym]
		for _, file := range slices.Sorted(maps.Keys(seen[sym])) {
			line := seen[sym][file]
			if !allowed[file] {
				found = append(found, fmt.Sprintf("%s:%d declares or references %s outside pinnedSnapshotExportSeamFiles", file, line, sym))
			}
			if pkgDir := path.Dir(file); allowlistedPkgs[pkgDir] {
				found = append(found, fmt.Sprintf("%s:%d references %s in package %s which still calls querycontract.WriteGraphReadError; migrate the package to tracing.WriteGraphReadError first",
					file, line, sym, pkgDir))
			}
		}
		for _, file := range slices.Sorted(maps.Keys(allowed)) {
			if _, ok := seen[sym][file]; !ok {
				found = append(found, fmt.Sprintf("%s no longer declares or references pinned symbol %s; update pinnedSnapshotExportSeamFiles", file, sym))
			}
		}
	}
	slices.Sort(found)
	return found, nil
}

func TestQueryWriteGraphReadErrorAllowlist(t *testing.T) {
	t.Parallel()
	total := 0
	for _, count := range allowedQueryContractWriteGraphReadErrorCalls {
		total += count
	}
	found, err := queryWriteGraphReadErrorProblems(repoRoot, tracingWriteGraphReadErrorWrapper, allowedQueryContractWriteGraphReadErrorCalls)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("verified %d allowlisted files (%d ceiling calls) plus %s", len(allowedQueryContractWriteGraphReadErrorCalls), total, tracingWriteGraphReadErrorWrapper)
	report(t, found)
}

func TestSnapshotExportSeamPins(t *testing.T) {
	t.Parallel()
	found, err := snapshotExportSeamProblems(repoRoot, pinnedSnapshotExportSeamFiles, allowedQueryContractWriteGraphReadErrorCalls)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}
