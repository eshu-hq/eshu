// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestTestsImportNoInternalPackages proves every test in this module
// compiles against the exported surface alone: an external consumer such as
// eshu-api cannot import any /internal/ path, so a test that does would
// pass here and fail for the consumer.
func TestTestsImportNoInternalPackages(t *testing.T) {
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob test files = %v, %v; want at least one", files, err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		parsed, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, spec := range parsed.Imports {
			if path := strings.Trim(spec.Path.Value, `"`); strings.Contains(path, "/internal/") {
				t.Errorf("%s imports %q: tests must use only the exported coreserve surface", name, path)
			}
		}
	}
}

// pinnedSurface is every exported top-level name of the package as
// "kind Name", sorted. A tag that widens or narrows the surface edits this
// list on purpose; any other change to the exported names fails the test.
var pinnedSurface = []string{
	"const AdminMutationBackfill",
	"const AdminMutationCollectorFailuresAcknowledge",
	"const AdminMutationDeadLetter",
	"const AdminMutationFindingColumnMissing",
	"const AdminMutationFindingColumnRequired",
	"const AdminMutationFindingColumnType",
	"const AdminMutationFindingIncompatibleFloor",
	"const AdminMutationFindingMigrationChanged",
	"const AdminMutationFindingMigrationMissing",
	"const AdminMutationFindingMigrationUnrecognized",
	"const AdminMutationFindingPrivilegeMissing",
	"const AdminMutationFindingRelationMissing",
	"const AdminMutationFindingSchemaMissing",
	"const AdminMutationIncompatibleFloorVariant",
	"const AdminMutationNVDBaselineTripClose",
	"const AdminMutationObjectFunction",
	"const AdminMutationObjectSchema",
	"const AdminMutationObjectSequence",
	"const AdminMutationObjectTable",
	"const AdminMutationPrivilegeDelete",
	"const AdminMutationPrivilegeExecute",
	"const AdminMutationPrivilegeInsert",
	"const AdminMutationPrivilegeSelect",
	"const AdminMutationPrivilegeUpdate",
	"const AdminMutationPrivilegeUsage",
	"const AdminMutationRecoverGenerations",
	"const AdminMutationRefinalize",
	"const AdminMutationReindex",
	"const AdminMutationReopen",
	"const AdminMutationReplay",
	"const AdminMutationRepositoryRetirements",
	"const AdminMutationSchemaCompatible",
	"const AdminMutationSchemaIncompatible",
	"const AdminMutationSchemaUnknown",
	"const AdminMutationScopeRetirements",
	"const AdminMutationSkip",
	"const AdminMutationWorkflowRetireUnclaimed",
	"const AuthModeBrowserSession",
	"const AuthModeScoped",
	"const AuthModeShared",
	"const CookieSecureAlways",
	"const CookieSecureAuto",
	"const CookieSecureModeEnv",
	"const GraphBackendNeo4j",
	"const GraphBackendNornicDB",
	"func AdminMutationOperations",
	"func AdminMutationSchemaProbeGrants",
	"func AuthContextFromContext",
	"func BuildAsk",
	"func BuildAuthWiring",
	"func BuildScopedTokenAuth",
	"func CodeContentReadGrants",
	"func CodeFlowReadGrants",
	"func CollectorFailureReadGrants",
	"func ContextWithSharedAuthContext",
	"func GovernanceAuditAppendGrants",
	"func GovernanceStatusConfigFromEnv",
	"func LoadAuthBootstrapMode",
	"func MountAdminBackfill",
	"func MountAdminCollectorFailuresAcknowledge",
	"func MountAdminDeadLetter",
	"func MountAdminNVDBaselineTripClose",
	"func MountAdminRecoverGenerations",
	"func MountAdminRefinalize",
	"func MountAdminReindex",
	"func MountAdminReopen",
	"func MountAdminReplay",
	"func MountAdminRepositoryRetirements",
	"func MountAdminScopeRetirements",
	"func MountAdminSkip",
	"func MountAdminWorkflowRetireUnclaimed",
	"func MountAnswerQualityScore",
	"func MountCodeBundles",
	"func MountCodeCallChain",
	"func MountCodeCallChainCompare",
	"func MountCodeCallGraphMetrics",
	"func MountCodeComplexity",
	"func MountCodeCypher",
	"func MountCodeDeadCode",
	"func MountCodeDeadCodeCrossRepo",
	"func MountCodeDeadCodeInvestigate",
	"func MountCodeDivergenceFindings",
	"func MountCodeDivergenceInvestigate",
	"func MountCodeDivergenceReport",
	"func MountCodeFlowCfgSummary",
	"func MountCodeFlowPdgSummary",
	"func MountCodeFlowReachingDef",
	"func MountCodeFlowTaintPath",
	"func MountCodeHardcodedSecrets",
	"func MountCodeImportsInvestigate",
	"func MountCodeQualityInspect",
	"func MountCodeRelationshipStory",
	"func MountCodeRelationships",
	"func MountCodeRouteCallers",
	"func MountCodeSearch",
	"func MountCodeStructureInventory",
	"func MountCodeSymbolSearch",
	"func MountCodeTopicInvestigation",
	"func MountCodeVisualize",
	"func MountInvestigationPacketRender",
	"func MountLanguageQuery",
	"func MountReportBundleCapture",
	"func MountReportBundleValidate",
	"func MountServiceIntelligenceReport",
	"func MountServiceReportCompose",
	"func NewBoundedConnector",
	"func NewBrowserSessionResolver",
	"func NewCodeContentReader",
	"func NewCodeContentRelationshipBuilder",
	"func NewCodeFlowReader",
	"func NewCodeHybridRankerFromEnv",
	"func NewCollectorFailureReader",
	"func NewCoreServeMux",
	"func NewGovernanceAuditAppender",
	"func NewGovernanceAuditStore",
	"func NewInstruments",
	"func NewOIDCRateLimiter",
	"func NewPrometheusMetricsTimeSeriesSource",
	"func NewPrometheusMetricsTimeSeriesSourceFromEnv",
	"func NewPrometheusMetricsTimeSeriesSourceFromEnvWithClient",
	"func OpenCodeGraph",
	"func ProbeAdminMutationSchema",
	"func ResolvePrometheusMetricsTimeSeriesConfigFromEnv",
	"func SecurityFindingsCoverageReadGrants",
	"func ValidateCookieSecureMode",
	"func WrapCoreAuth",
	"type AdminIdentityMutationHandler",
	"type AdminIdentityReadHandler",
	"type AdminMutationDeps",
	"type AdminMutationGrant",
	"type AdminMutationObjectKind",
	"type AdminMutationOperation",
	"type AdminMutationOperationID",
	"type AdminMutationPrivilege",
	"type AdminMutationSchemaFinding",
	"type AdminMutationSchemaFindingKind",
	"type AdminMutationSchemaReport",
	"type AdminMutationSchemaVerdict",
	"type AdminProviderConfigMutationHandler",
	"type AdminProviderConfigReadHandler",
	"type AskDeps",
	"type AskResult",
	"type AuthContext",
	"type AuthMode",
	"type AuthProviderItem",
	"type AuthProviderListHandler",
	"type AuthProviderStore",
	"type AuthWiringDeps",
	"type BrowserSessionHandler",
	"type BrowserSessionListHandler",
	"type BrowserSessionListItem",
	"type BrowserSessionResolver",
	"type CodeCypherDeps",
	"type CodeDeadCodeDeps",
	"type CodeDivergenceDeps",
	"type CodeFlowCfgSummaryDeps",
	"type CodeFlowDeps",
	"type CodeGraph",
	"type CodeGraphDeps",
	"type CodeGraphScanDeps",
	"type CodeHardcodedSecretsDeps",
	"type CodeInvestigationDeps",
	"type CodeRelationshipsDeps",
	"type CodeSearchDeps",
	"type CookieSecureMode",
	"type CoreAuthWiring",
	"type CoreServeDeps",
	"type GitHubLoginHandler",
	"type GovernanceAuditAppender",
	"type GovernanceAuditEvent",
	"type GovernanceAuditSummary",
	"type GovernanceAuditSummaryReader",
	"type GovernanceStatusConfig",
	"type GraphBackend",
	"type GraphQuery",
	"type Instruments",
	"type LanguageQueryDeps",
	"type LocalIdentityHandler",
	"type LocalIdentityPasswordReset",
	"type MetricPoint",
	"type MetricsRangeQuery",
	"type MetricsTimeSeriesSource",
	"type OIDCLoginHandler",
	"type OIDCRateLimiter",
	"type ProfileHandler",
	"type PrometheusMetricsTimeSeriesConfig",
	"type QueryProfile",
	"type SAMLHandler",
	"type SAMLPrincipal",
	"type SAMLProviderConfig",
	"type ScopedTokenAuth",
	"type ScopedTokenDeps",
	"type ScopedTokenResolver",
	"type ServiceIntelligenceReportDeps",
	"type SetupHandler",
	"type SetupOwner",
	"type SignInPolicy",
	"type SignInPolicyMutationHandler",
	"type SignInPolicyReadHandler",
	"type SignInPolicyReadStore",
	"type SignInPolicyUpdateRequest",
	"var ErrAdminMutationSchemaProbeInput",
}

// TestExportedSurfaceIsPinned compares the exported top-level names of the
// non-test sources with pinnedSurface, so a name cannot appear in or vanish
// from a tag by accident. Methods are not listed: they belong to the core
// types the aliases name.
func TestExportedSurfaceIsPinned(t *testing.T) {
	got := exportedNames(t)
	if !slices.IsSorted(pinnedSurface) {
		t.Fatal("pinnedSurface is not sorted")
	}
	want := make(map[string]bool, len(pinnedSurface))
	for _, name := range pinnedSurface {
		want[name] = true
	}
	have := make(map[string]bool, len(got))
	for _, name := range got {
		have[name] = true
		if !want[name] {
			t.Errorf("unexpected exported name %q: add it to pinnedSurface only with a version bump", name)
		}
	}
	for _, name := range pinnedSurface {
		if !have[name] {
			t.Errorf("missing exported name %q", name)
		}
	}
	if len(got) != len(pinnedSurface) {
		t.Errorf("exported names = %d; want %d", len(got), len(pinnedSurface))
	}
}

// exportedNames parses every non-test .go file in the package directory and
// returns its exported top-level names as "kind Name", sorted.
func exportedNames(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob sources: %v", err)
	}
	fset := token.NewFileSet()
	var names []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range parsed.Decls {
			names = append(names, declNames(decl)...)
		}
	}
	slices.Sort(names)
	return names
}

func declNames(decl ast.Decl) []string {
	var names []string
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv == nil && d.Name.IsExported() {
			names = append(names, "func "+d.Name.Name)
		}
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				if s.Name.IsExported() {
					names = append(names, "type "+s.Name.Name)
				}
			case *ast.ValueSpec:
				for _, n := range s.Names {
					if n.IsExported() {
						names = append(names, d.Tok.String()+" "+n.Name)
					}
				}
			}
		}
	}
	return names
}

// TestGoModNoReplaceDirectives enforces the standalone go/coreserve module
// contract: zero local replace directives and an explicit pseudo-version
// require on github.com/eshu-hq/eshu/go so external consumers resolve the
// tagged commit cleanly.
func TestGoModNoReplaceDirectives(t *testing.T) {
	raw, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	if err := checkStandaloneGoMod(string(raw)); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		content string
		wantErr bool
	}{
		{
			name:    "valid pseudo-version require",
			content: "module example\nrequire (\n\tgithub.com/eshu-hq/eshu/go v0.0.0-20261206184725-828c009e9af9\n)\n",
			wantErr: false,
		},
		{
			name:    "space replace rejected",
			content: "module example\nrequire github.com/eshu-hq/eshu/go v0.0.0-20261206184725-828c009e9af9\nreplace foo => ../foo\n",
			wantErr: true,
		},
		{
			name:    "tab replace rejected",
			content: "module example\nrequire github.com/eshu-hq/eshu/go v0.0.0-20261206184725-828c009e9af9\nreplace\tfoo => ../foo\n",
			wantErr: true,
		},
		{
			name:    "block replace without space rejected",
			content: "module example\nrequire github.com/eshu-hq/eshu/go v0.0.0-20261206184725-828c009e9af9\nreplace(\n\tfoo => ../foo\n)\n",
			wantErr: true,
		},
		{
			name:    "missing parent pseudo-version rejected",
			content: "module example\nrequire github.com/eshu-hq/eshu/go v0.9.0\n",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkStandaloneGoMod(tc.content)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %q, got nil", tc.name)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.name, err)
			}
		})
	}
}

func checkStandaloneGoMod(raw string) error {
	_, err := standaloneParentPseudoVersion(raw)
	return err
}

func standaloneParentPseudoVersion(raw string) (string, error) {
	var parentVersion string
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "replace" || strings.HasPrefix(trimmed, "replace(") {
			return "", fmt.Errorf("go.mod must not contain replace directives: %q", trimmed)
		}
		if fields[0] == "require" && len(fields) >= 3 && fields[1] == "github.com/eshu-hq/eshu/go" && strings.HasPrefix(fields[2], "v0.0.0-") {
			parentVersion = fields[2]
		} else if fields[0] == "github.com/eshu-hq/eshu/go" && len(fields) >= 2 && strings.HasPrefix(fields[1], "v0.0.0-") {
			parentVersion = fields[1]
		}
	}
	if parentVersion == "" {
		return "", fmt.Errorf("go.mod must pin github.com/eshu-hq/eshu/go to an explicit v0.0.0-... pseudo-version")
	}
	return parentVersion, nil
}

// pinnedCoreserveRelease names the release version documented alongside the
// pinned parent pseudo-version in doc.go's Module discipline paragraph.
const pinnedCoreserveRelease = "v0.9.29"

// TestDocGoMatchesGoModParentPin ensures doc.go documents the exact parent
// pseudo-version, main commit, and pinnedCoreserveRelease label.
func TestDocGoMatchesGoModParentPin(t *testing.T) {
	goModRaw, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	wantPin, err := standaloneParentPseudoVersion(string(goModRaw))
	if err != nil {
		t.Fatal(err)
	}
	docRaw, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatalf("read doc.go: %v", err)
	}
	if err := checkDocGoParentPin(string(docRaw), wantPin, pinnedCoreserveRelease); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, docText, pin, ver string
		wantErr                 bool
	}{
		{"matching parent pin", "// Module discipline: parent require pins the pseudo-version\n// v0.0.0-20261210225027-ca144f438a77 (main commit ca144f438a77, v0.9.19),\npackage coreserve\n", "v0.0.0-20261210225027-ca144f438a77", "v0.9.19", false},
		{"stale parent pin rejected", "// Module discipline: parent require pins the pseudo-version\n// v0.0.0-20261210190937-ea3186af0e61 (main commit ea3186af0e61, v0.9.18),\npackage coreserve\n", "v0.0.0-20261210225027-ca144f438a77", "v0.9.19", true},
		{"stale main-commit label rejected", "// Module discipline: parent require pins the pseudo-version\n// v0.0.0-20261210225027-ca144f438a77 (main commit ea3186af0e61, v0.9.19),\npackage coreserve\n", "v0.0.0-20261210225027-ca144f438a77", "v0.9.19", true},
		{"stale release version label rejected", "// Module discipline: parent require pins the pseudo-version\n// v0.0.0-20261210225027-ca144f438a77 (main commit ca144f438a77, v0.9.18),\npackage coreserve\n", "v0.0.0-20261210225027-ca144f438a77", "v0.9.19", true},
		{"stale pin with new pin elsewhere", "// v0.0.0-20261210225027-ca144f438a77\n// Module discipline: parent require pins the pseudo-version\n// v0.0.0-20261210190937-ea3186af0e61 (main commit ea3186af0e61, v0.9.18),\npackage coreserve\n", "v0.0.0-20261210225027-ca144f438a77", "v0.9.19", true},
		{"duplicated anchor phrase rejected", "// parent require pins the pseudo-version\n// v0.0.0-20261210225027-ca144f438a77 (main commit ca144f438a77, v0.9.19)\n// Module discipline: parent require pins the pseudo-version\n// v0.0.0-20261210190937-ea3186af0e61 (main commit ea3186af0e61, v0.9.18),\npackage coreserve\n", "v0.0.0-20261210225027-ca144f438a77", "v0.9.19", true},
		{"missing section or anchor rejected", "// package docs without pin\npackage coreserve\n", "v0.0.0-20261210225027-ca144f438a77", "v0.9.19", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkDocGoParentPin(tc.docText, tc.pin, tc.ver); (err != nil) != tc.wantErr {
				t.Fatalf("%q: err=%v wantErr=%v", tc.name, err, tc.wantErr)
			}
		})
	}
}

func checkDocGoParentPin(docText, wantPin, wantVer string) error {
	const section = "Module discipline:"
	const anchor = "parent require pins the pseudo-version"
	if n := strings.Count(docText, section); n != 1 {
		return fmt.Errorf("doc.go has %d %q sections, want 1", n, section)
	}
	if n := strings.Count(docText, anchor); n != 1 {
		return fmt.Errorf("doc.go has %d %q anchors, want 1", n, anchor)
	}
	_, sec, _ := strings.Cut(docText, section)
	_, after, ok := strings.Cut(sec, anchor)
	if !ok {
		return fmt.Errorf("doc.go %q anchor must appear inside %q", anchor, section)
	}
	var toks []string
	for _, tok := range strings.Fields(after) {
		if tok != "//" {
			toks = append(toks, tok)
		}
	}
	if len(toks) == 0 {
		return fmt.Errorf("doc.go missing version token after %q", anchor)
	}
	if got := strings.TrimRight(toks[0], ",.;)"); got != wantPin {
		return fmt.Errorf("doc.go Module discipline parent pin = %q, want %q", got, wantPin)
	}
	wantSHA := wantPin[strings.LastIndex(wantPin, "-")+1:]
	wantLabel := fmt.Sprintf("(main commit %s, %s)", wantSHA, wantVer)
	if rest := strings.Join(toks[1:], " "); !strings.HasPrefix(rest, wantLabel) {
		return fmt.Errorf("doc.go Module discipline label after %q does not start with %q", wantPin, wantLabel)
	}
	return nil
}
