// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	queryclouddns "github.com/eshu-hq/eshu/go/internal/query/cloud/dns"
	querydeployconfig "github.com/eshu-hq/eshu/go/internal/query/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	queryownership "github.com/eshu-hq/eshu/go/internal/query/ownership"
	runtimedeclaration "github.com/eshu-hq/eshu/go/internal/query/runtime/declaration"
	querysecurity "github.com/eshu-hq/eshu/go/internal/query/security"
	computeposture "github.com/eshu-hq/eshu/go/internal/query/security/compute/posture"
	remediationprogress "github.com/eshu-hq/eshu/go/internal/query/security/progress"
	trustedadvisor "github.com/eshu-hq/eshu/go/internal/query/security/trusted/advisor"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	tfcatalog "github.com/eshu-hq/eshu/go/internal/query/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
)

// productionRouterGlob names the composition-root files whose handler literals
// and assignments define what production wires (BuildCoreRouter and the
// adapters it calls).
const productionRouterGlob = "../../serve_*.go"

// serviceIntelWiringFile builds the service intelligence report handler
// outside query's serve_*.go (buildServiceIntelligenceReportHandler in
// go/coreserve/service_intelligence.go).
const serviceIntelWiringFile = "../../../../coreserve/service_intelligence.go"

const (
	profileNotAStore     = "the query profile, not a store; empty means ProfileProduction, and a route the production profile rejects sets ProfileLocalAuthoritative in its probe"
	loggerNotAStore      = "structured logging only; reads no store"
	instrumentsNotAStore = "OTEL instruments only; reads no store"
)

// handlerPorts states, for one probed handler type, the composite literal that
// builds it in serve_router.go and why a probe may leave a production port
// unset. Every production port without an entry in omitted must be set on the
// handler each probe serves. unset lists exported fields production never
// assigns, so a new field fails until someone classifies it.
type handlerPorts struct {
	literal string
	omitted map[string]string
	unset   map[string]string
}

// probedHandlerPorts covers every handler type a handler probe serves.
var probedHandlerPorts = map[reflect.Type]handlerPorts{
	reflect.TypeFor[query.CodeHandler](): {literal: "CodeHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Logger": loggerNotAStore,
	}},
	reflect.TypeFor[query.PackageRegistryHandler](): {literal: "PackageRegistryHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.InfraHandler](): {literal: "InfraHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Instruments": instrumentsNotAStore,
	}},
	reflect.TypeFor[query.ImpactHandler](): {literal: "ImpactHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore,
	}},
	reflect.TypeFor[query.CompareHandler](): {literal: "CompareHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.RepositoryHandler](): {literal: "RepositoryHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore,
	}},
	reflect.TypeFor[query.EntityHandler](): {
		literal: "EntityHandler",
		omitted: map[string]string{
			"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore,
		},
	},
	reflect.TypeFor[query.ImageHandler](): {literal: "ImageHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.DependenciesHandler](): {literal: "DependenciesHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Instruments": instrumentsNotAStore,
	}},
	reflect.TypeFor[query.CodeownersOwnershipHandler](): {literal: "CodeownersOwnershipHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Instruments": instrumentsNotAStore,
	}},
	reflect.TypeFor[queryownership.Handler](): {literal: "queryownership.Handler", omitted: map[string]string{
		"Profile": profileNotAStore, "Instruments": instrumentsNotAStore,
	}},
	reflect.TypeFor[query.EvidenceHandler](): {literal: "EvidenceHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.ContentHandler](): {literal: "ContentHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.LanguageQueryHandler](): {literal: "LanguageQueryHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore,
	}},
	reflect.TypeFor[query.IaCHandler](): {literal: "IaCHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.ServiceCatalogHandler](): {literal: "ServiceCatalogHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.SemanticSearchHandler](): {literal: "SemanticSearchHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
		"LocalHybrid": "config-gated: nil under the default (disabled) semantic embedding config; when enabled it reads " +
			"the eshu_search_vector metadata and value tables, which this audit does not record",
	}},
	reflect.TypeFor[query.SupplyChainHandler](): {literal: "SupplyChainHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore,
		"SuppressionMutations": "the write port of POST /api/v0/supply-chain/impact/suppressions, a mutation no read " +
			"capability serves; the read routes never call it",
	}},
	reflect.TypeFor[query.CICDHandler](): {literal: "CICDHandler", omitted: map[string]string{
		"Profile": profileNotAStore, "Logger": loggerNotAStore,
	}},
	reflect.TypeFor[supplyreadmodel.Handler](): {literal: "supplyreadmodel.Handler", omitted: map[string]string{
		"Profile": profileNotAStore, "Logger": loggerNotAStore,
	}},
	reflect.TypeFor[query.SecretsIAMHandler](): {literal: "SecretsIAMHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.WorkItemHandler](): {literal: "WorkItemHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.StatusHandler]():           {literal: "StatusHandler", omitted: map[string]string{"Profile": profileNotAStore, "Governance": statusGovernanceNotAStore, "NarrationPosture": statusNarrationPostureUnset}},
	reflect.TypeFor[query.TagHistoryHandler]():       graphLaneTagHistoryPorts,
	reflect.TypeFor[runtimedeclaration.Handler]():    graphLaneRuntimeDeclarationPorts,
	reflect.TypeFor[query.SSMHostInventoryHandler](): graphLaneSSMHostPorts,
	reflect.TypeFor[manifest.Handler]():              {literal: "manifest.Handler", omitted: map[string]string{"Profile": profileNotAStore, "Instruments": instrumentsNotAStore}},
	reflect.TypeFor[querysecurity.Handler]():         {literal: "querysecurity.Handler", omitted: map[string]string{"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore}},
	reflect.TypeFor[computeposture.Handler](): {
		literal: "computeposture.Handler",
		omitted: map[string]string{"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore},
	},
	reflect.TypeFor[remediationprogress.Handler]():            {literal: "remediationprogress.Handler", omitted: map[string]string{"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore}},
	reflect.TypeFor[trustedadvisor.Handler]():                 {literal: "trustedadvisor.Handler", omitted: map[string]string{"Profile": profileNotAStore, "Logger": loggerNotAStore, "Instruments": instrumentsNotAStore}},
	reflect.TypeFor[querydeployconfig.Handler]():              {literal: "deployconfig.Handler", omitted: map[string]string{"Profile": profileNotAStore, "Instruments": instrumentsNotAStore}},
	reflect.TypeFor[query.AdminHandler]():                     catalogLookupAdminPorts,
	reflect.TypeFor[query.AdminRetirementHandler]():           catalogLookupRetirementPorts,
	reflect.TypeFor[query.AdminIdentityReadHandler]():         adminIdentityReadPorts,
	reflect.TypeFor[query.DocumentationHandler]():             factLaneDocumentationPorts,
	reflect.TypeFor[query.SemanticEvidenceHandler]():          factLaneSemanticEvidencePorts,
	reflect.TypeFor[query.CloudInventoryHandler]():            factLaneCloudInventoryPorts,
	reflect.TypeFor[queryclouddns.Handler]():                  factLaneCloudDNSPorts,
	reflect.TypeFor[tfcatalog.Handler]():                      factLaneTerraformCatalogPorts,
	reflect.TypeFor[query.FreshnessHandler]():                 factLaneFreshnessPorts,
	reflect.TypeFor[query.GraphEntityInventoryHandler]():      {literal: "GraphEntityInventoryHandler", omitted: map[string]string{"Profile": profileNotAStore}},
	reflect.TypeFor[query.IncidentHandler]():                  {literal: "IncidentHandler", omitted: map[string]string{"Profile": profileNotAStore}},
	reflect.TypeFor[query.KubernetesHandler]():                {literal: "KubernetesHandler", omitted: map[string]string{"Profile": profileNotAStore}},
	reflect.TypeFor[obsassets.Handler]():                      {literal: "obsassets.Handler", omitted: map[string]string{"Profile": profileNotAStore}},
	reflect.TypeFor[query.CloudRuntimeDriftHandler]():         {literal: "CloudRuntimeDriftHandler", omitted: map[string]string{"Profile": profileNotAStore}},
	reflect.TypeFor[query.TerraformConfigStateDriftHandler](): {literal: "TerraformConfigStateDriftHandler", omitted: map[string]string{"Profile": profileNotAStore}},
	reflect.TypeFor[query.ObservabilityCoverageHandler]():     {literal: "ObservabilityCoverageHandler", omitted: map[string]string{"Profile": profileNotAStore}},
	reflect.TypeFor[serviceintelhttp.ReportHandler]():         {literal: "serviceintelhttp.ReportHandler"},
}

// productionPorts parses the composition-root files and returns, per handler
// type name, the fields production assigns: the keys of each composite literal
// of that type, plus fields assigned through a parameter of that pointer type
// (startCoreInfraSearchKeyRead sets InfraHandler.SearchKey and EntityHandler.InfraSearchKey after the literal)
// or through an APIRouter field (router.Admin.Recovery, routerFieldLiteral).
func productionPorts(t *testing.T) map[string][]string {
	t.Helper()
	files, err := filepath.Glob(productionRouterGlob)
	if err != nil || len(files) == 0 {
		t.Fatalf("no composition-root files at %s: %v", productionRouterGlob, err)
	}
	files = append(files, serviceIntelWiringFile)
	ports := map[string][]string{}
	add := func(typeName, field string) {
		if !slices.Contains(ports[typeName], field) {
			ports[typeName] = append(ports[typeName], field)
		}
	}
	fset := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit:
				name := typeName(n.Type)
				if _, seen := ports[name]; name != "" && !seen {
					ports[name] = []string{} // a literal with no keys wires no port
				}
				for _, element := range n.Elts {
					if kv, ok := element.(*ast.KeyValueExpr); ok {
						if key, ok := kv.Key.(*ast.Ident); ok && name != "" {
							add(name, key.Name)
						}
					}
				}
			case *ast.FuncDecl:
				params := map[string]string{}
				for _, field := range n.Type.Params.List {
					if star, ok := field.Type.(*ast.StarExpr); ok {
						for _, param := range field.Names {
							params[param.Name] = typeName(star.X)
						}
					}
				}
				if n.Body == nil {
					return true
				}
				ast.Inspect(n.Body, func(inner ast.Node) bool {
					assign, ok := inner.(*ast.AssignStmt)
					if !ok {
						return true
					}
					for _, lhs := range assign.Lhs {
						sel, ok := lhs.(*ast.SelectorExpr)
						if !ok {
							continue
						}
						if recv, ok := sel.X.(*ast.Ident); ok && params[recv.Name] != "" {
							add(params[recv.Name], sel.Sel.Name)
						}
						if literal := routerFieldLiteral(sel.X); literal != "" {
							add(literal, sel.Sel.Name)
						}
					}
					return true
				})
			}
			return true
		})
	}
	return ports
}

// routerFieldLiteral returns the handler literal name for x when x selects an
// APIRouter handler field (router.Admin), so a port assigned after the router
// is built (router.Admin.Recovery = ..., serve_adapters_data.go) counts as a
// production port. Only handler types probedHandlerPorts covers resolve. It
// does not check that the receiver is an *APIRouter: any x.<APIRouter field
// name>.<port> counts, which can only add production ports, never drop one.
func routerFieldLiteral(x ast.Expr) string {
	sel, ok := x.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	if _, ok := sel.X.(*ast.Ident); !ok {
		return ""
	}
	field, ok := reflect.TypeFor[query.APIRouter]().FieldByName(sel.Sel.Name)
	if !ok || field.Type.Kind() != reflect.Pointer {
		return ""
	}
	return probedHandlerPorts[field.Type.Elem()].literal
}

func typeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		if pkg, ok := e.X.(*ast.Ident); ok {
			return pkg.Name + "." + e.Sel.Name
		}
	}
	return ""
}

// portGaps returns every way the handler h a probe served differs from the
// production wiring: a production port left unset without a stated reason, an
// omission or unset entry that has gone stale, and an exported field nobody
// classified.
func portGaps(h any, spec handlerPorts, production []string) []string {
	var gaps []string
	value := reflect.ValueOf(h)
	if value.Kind() != reflect.Pointer || value.Elem().Kind() != reflect.Struct {
		return []string{fmt.Sprintf("probe served %T, not a pointer to a handler struct", h)}
	}
	value = value.Elem()
	for _, field := range production {
		got := value.FieldByName(field)
		if !got.IsValid() {
			gaps = append(gaps, fmt.Sprintf("production assigns %s, which %s does not have", field, value.Type()))
			continue
		}
		if _, ok := spec.omitted[field]; !ok && got.IsZero() {
			gaps = append(gaps, fmt.Sprintf("probe leaves production port %s.%s unset", value.Type(), field))
		}
	}
	for field, reason := range spec.omitted {
		if !slices.Contains(production, field) || strings.TrimSpace(reason) == "" {
			gaps = append(gaps, fmt.Sprintf("omission %s.%s is stale or has no reason", value.Type(), field))
		}
	}
	for field, reason := range spec.unset {
		if slices.Contains(production, field) || strings.TrimSpace(reason) == "" {
			gaps = append(gaps, fmt.Sprintf("unset entry %s.%s is stale or has no reason", value.Type(), field))
		}
	}
	for i := 0; i < value.NumField(); i++ {
		field := value.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		if _, ok := spec.unset[field.Name]; !ok && !slices.Contains(production, field.Name) {
			gaps = append(gaps, fmt.Sprintf("field %s.%s is neither wired by production nor classified in unset", value.Type(), field.Name))
		}
	}
	return gaps
}

// TestHandlerProbesWireEveryProductionPort is the structural guard behind the
// handler probes: a probe that wires fewer ports than serve_router.go never
// records the reads the missing ports make, so the audit passes a declaration
// that is too narrow. Every handler a probe serves must set every port
// production assigns, or name the reason it may stay unset.
func TestHandlerProbesWireEveryProductionPort(t *testing.T) {
	production := productionPorts(t)
	used := map[reflect.Type]bool{}
	for _, r := range registeredProbeRuns() {
		p, h := r.probe, r.handler
		handlerType := reflect.TypeOf(h)
		if handlerType.Kind() == reflect.Pointer {
			handlerType = handlerType.Elem()
		}
		if delegatedPortPinned[handlerType] {
			continue // TestDelegatedPortPin pins it; production builds it outside serve_*.go
		}
		spec, ok := probedHandlerPorts[handlerType]
		if !ok {
			t.Errorf("%s / %s serves %s, which probedHandlerPorts does not cover", p.capability, p.variant, handlerType)
			continue
		}
		used[handlerType] = true
		ports, ok := production[spec.literal]
		if !ok {
			t.Errorf("%s: serve_router.go has no %s literal", handlerType, spec.literal)
			continue
		}
		for _, gap := range portGaps(h, spec, ports) {
			t.Errorf("%s / %s: %s", p.capability, p.variant, gap)
		}
	}
	for handlerType := range probedHandlerPorts {
		if !used[handlerType] {
			t.Errorf("probedHandlerPorts covers %s, which no handler probe serves", handlerType)
		}
	}
}

// TestPortGuardCatchesAnUnderWiredProbe is the seeded RED/GREEN pair for the
// guard. RED: the package registry probe with its collector readiness port
// removed, the shape that hid read_table:collector_instances, must report that
// port; a production field the probe does not set and a struct field nobody
// classified must each report too. GREEN: the production-wired handler reports
// nothing.
func TestPortGuardCatchesAnUnderWiredProbe(t *testing.T) {
	production := productionPorts(t)
	spec := probedHandlerPorts[reflect.TypeFor[query.PackageRegistryHandler]()]
	ports := production[spec.literal]
	if !slices.Contains(ports, "CollectorReadiness") {
		t.Fatalf("serve_router.go no longer wires PackageRegistryHandler.CollectorReadiness: %v", ports)
	}

	wired := wiredRegistryHandler(&audit.Recorder{}, &audit.GraphRecorder{})
	if gaps := portGaps(wired, spec, ports); len(gaps) != 0 {
		t.Fatalf("GREEN: the production-wired registry handler reports gaps: %v", gaps)
	}

	under := wiredRegistryHandler(&audit.Recorder{}, &audit.GraphRecorder{})
	under.CollectorReadiness = nil
	if gaps := portGaps(under, spec, ports); len(gaps) != 1 || !strings.Contains(gaps[0], ".CollectorReadiness unset") {
		t.Fatalf("RED: the registry handler without CollectorReadiness did not report that port; got %v", gaps)
	}

	type fakeHandler struct {
		Store, Added, Unclassified any
	}
	fake := &fakeHandler{Store: struct{}{}}
	gaps := portGaps(fake, handlerPorts{}, []string{"Store", "Added"})
	want := []string{".Added unset", ".Unclassified is neither wired"}
	if len(gaps) != len(want) {
		t.Fatalf("RED: the fake handler reported %v, want one gap each for %v", gaps, want)
	}
	for i, fragment := range want {
		if !strings.Contains(gaps[i], fragment) {
			t.Errorf("RED: gap %d is %q, want it to name %q", i, gaps[i], fragment)
		}
	}
}
