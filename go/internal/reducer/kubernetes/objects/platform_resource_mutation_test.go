// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestDecodePlatformResourceErrorWrappingAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("nil payload returns required string error", func(t *testing.T) {
		t.Parallel()
		env := platformEnvelope(t, "f-nil-payload", nil)
		env.Payload = nil
		_, err := DecodePlatformResource(env)
		if !errors.Is(err, errPlatformResourceRequiredString) {
			t.Fatalf("err = %v, want errors.Is(errPlatformResourceRequiredString)", err)
		}
	})

	t.Run("present nil required field wraps errPlatformResourceRequiredString", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-nil", map[string]any{
			"family":                 "karpenter",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   "NodePool",
		})
		payload["object_id"] = nil
		_, err := DecodePlatformResource(platformEnvelope(t, "f-nil-val", payload))
		if !errors.Is(err, errPlatformResourceRequiredString) {
			t.Fatalf("err = %v, want errors.Is(errPlatformResourceRequiredString)", err)
		}
	})

	t.Run("non-string required field wraps errPlatformResourceRequiredString", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-int", map[string]any{
			"family":                 "karpenter",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   42,
		})
		_, err := DecodePlatformResource(platformEnvelope(t, "f-int-val", payload))
		if !errors.Is(err, errPlatformResourceRequiredString) {
			t.Fatalf("err = %v, want errors.Is(errPlatformResourceRequiredString)", err)
		}
	})

	t.Run("unmarshalable payload wraps json UnsupportedTypeError", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-chan", map[string]any{
			"family":                 "karpenter",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   "NodePool",
			"unmarshalable":          make(chan int),
		})
		_, err := DecodePlatformResource(platformEnvelope(t, "f-chan", payload))
		var unsupported *json.UnsupportedTypeError
		if !errors.As(err, &unsupported) {
			t.Fatalf("err = %v, want errors.As(*json.UnsupportedTypeError)", err)
		}
	})

	t.Run("wrong nested type wraps json UnmarshalTypeError and surfaces field", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-bad-cond", map[string]any{
			"family":                 "karpenter",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   "NodePool",
			"conditions":             "not-a-slice",
		})
		_, err := DecodePlatformResource(platformEnvelope(t, "f-bad-cond", payload))
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			t.Fatalf("err = %v, want errors.As(*json.UnmarshalTypeError)", err)
		}
		var factErr *factschema.DecodeError
		if !errors.As(err, &factErr) || factErr.Field != "conditions" {
			t.Fatalf("FactError = %+v, want Field=conditions", factErr)
		}
	})

	t.Run("unknown family wraps errPlatformResourceUnknownFamily", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-flux", map[string]any{
			"family":                 "flux",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   "NodePool",
		})
		_, err := DecodePlatformResource(platformEnvelope(t, "f-flux", payload))
		if !errors.Is(err, errPlatformResourceUnknownFamily) {
			t.Fatalf("err = %v, want errors.Is(errPlatformResourceUnknownFamily)", err)
		}
	})
}

func TestParsePlatformGVRAndKindAndGroupBoundaries(t *testing.T) {
	t.Parallel()

	invalidGVRs := []string{
		"",
		" argoproj.io/v1alpha1/appprojects",
		"argoproj.io/v1alpha1/appprojects ",
		"argoproj.io/v1alpha1",
		"a/b/c/d",
		"/v1/appprojects",
		"argoproj.io//appprojects",
		"argoproj.io/v1/",
		"argoproj.io/ v1 /appprojects",
		"argoproj.io/v1/ appprojects",
		" argoproj.io/v1/appprojects",
	}
	for _, gvr := range invalidGVRs {
		if g, v, r, ok := ParsePlatformGVR(gvr); ok {
			t.Errorf("ParsePlatformGVR(%q) = (%q,%q,%q,true), want ok=false", gvr, g, v, r)
		}
	}
	g, v, r, ok := ParsePlatformGVR("argoproj.io/v1alpha1/appprojects")
	if !ok || g != "argoproj.io" || v != "v1alpha1" || r != "appprojects" {
		t.Fatalf("parsePlatformGVR valid = (%q,%q,%q,%v)", g, v, r, ok)
	}

	validKinds := []string{"A", "Z09azAZ", "XRole9", "XRole0", strings.Repeat("A", maxKubernetesKindLength)}
	for _, k := range validKinds {
		if !isValidKubernetesKind(k) {
			t.Errorf("isValidKubernetesKind(%q) = false, want true", k)
		}
	}
	invalidKinds := []string{"", "aRole", "9Role", "Role:", "Role/", "Role@", strings.Repeat("A", maxKubernetesKindLength+1)}
	for _, k := range invalidKinds {
		if isValidKubernetesKind(k) {
			t.Errorf("isValidKubernetesKind(%q) = true, want false", k)
		}
	}

	if !isDeniedDynamicPlatformGroup("batch") || !isDeniedDynamicPlatformGroup("core") {
		t.Error("single-label built-in groups must be denied for dynamic crossplane resources")
	}
	if isDeniedDynamicPlatformGroup("platform.example.org") {
		t.Error("custom DNS group platform.example.org must be allowed")
	}

	// Prove batch/v1/widgets (dotless group, non-reserved resource) quarantines via isDeniedDynamicPlatformGroup.
	env := platformEnvelope(t, "f-batch-widget", objectPayload("obj-batch-widget", map[string]any{
		"family":                 "crossplane",
		"group_version_resource": "batch/v1/widgets",
		"kind":                   "Widget9",
	}))
	res, _ := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{env}})
	if len(res.Quarantined) != 1 || res.Quarantined[0].Field != "group_version_resource" {
		t.Fatalf("batch/v1/widgets quarantined = %+v, want 1 group_version_resource quarantine", res.Quarantined)
	}
	_ = cloud.KubernetesPlatformResourceFactKind
}

func TestResolvePlatformResourceKindErrorWrapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		family  string
		gvr     string
		kind    string
		wantErr error
	}{
		{"invalid GVR", "argocd", "bad-gvr", "AppProject", errPlatformResourceInvalidGVR},
		{"family mismatch", "grafana", "argoproj.io/v1alpha1/appprojects", "AppProject", errPlatformResourceFamilyMismatch},
		{"unauthoritative static group", "argocd", "evil.example.io/v1/appprojects", "AppProject", errPlatformResourceUnmappedGVR},
		{"unmapped non-crossplane GVR", "argocd", "argoproj.io/v1alpha1/widgets", "Widget", errPlatformResourceUnmappedGVR},
		{"denied dynamic group", "crossplane", "batch/v1/widgets", "Widget", errPlatformResourceUnmappedGVR},
		{"reserved non-platform resource", "crossplane", "platform.example.org/v1/deployments", "Deployment", errPlatformResourceUnmappedGVR},
		{"denied core resource", "crossplane", "platform.example.org/v1/secrets", "Secret", errPlatformResourceUnmappedGVR},
		{"invalid dynamic kind", "crossplane", "platform.example.org/v1/xroles", "bad-kind", errPlatformResourceInvalidKind},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ResolvePlatformResourceKind(tc.family, tc.gvr, tc.kind)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ResolvePlatformResourceKind(%q,%q,%q) err = %v, want errors.Is(%v)", tc.family, tc.gvr, tc.kind, err, tc.wantErr)
			}
		})
	}
}

func TestProjectPlatformResourceStripsSchemedPackageRefCredentials(t *testing.T) {
	t.Parallel()

	digestDep := "ghcr.io/example/dep@sha256:0123456789abcdef"
	env := platformEnvelope(t, "f-pkg-cred", objectPayload("pr-pkg-cred", map[string]any{
		"family":                 "crossplane",
		"group_version_resource": "pkg.crossplane.io/v1/configurations",
		"kind":                   "Configuration",
		"crossplane": map[string]any{
			"package_ref": "https://user:pass@registry.example.com/org/pkg:v1",
			"depends_on_refs": []string{
				"https://tok:secret@registry.example.com/org/dep:v2",
				digestDep,
			},
		},
	}))

	res, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{env}})
	if len(res.Quarantined) != 0 {
		t.Fatalf("unexpected quarantine: %+v", res.Quarantined)
	}
	row, ok := rowsByID(w)["pr-pkg-cred"]
	if !ok {
		t.Fatalf("missing projected row pr-pkg-cred")
	}
	cp, ok := row.MetadataSummary["crossplane"].(map[string]any)
	if !ok {
		t.Fatalf("crossplane summary = %T, want map[string]any", row.MetadataSummary["crossplane"])
	}
	if got := cp["package_ref"]; got != "https://registry.example.com/org/pkg:v1" {
		t.Fatalf("package_ref = %v, want credentials stripped", got)
	}
	deps, ok := cp["depends_on_refs"].([]string)
	if !ok || len(deps) != 2 {
		t.Fatalf("depends_on_refs = %#v, want 2 strings", cp["depends_on_refs"])
	}
	if deps[0] != digestDep {
		t.Fatalf("depends_on_refs[0] = %q, want digest preserved %q", deps[0], digestDep)
	}
	if deps[1] != "https://registry.example.com/org/dep:v2" {
		t.Fatalf("depends_on_refs[1] = %q, want credentials stripped", deps[1])
	}
	raw, err := json.Marshal(row.MetadataSummary)
	if err != nil {
		t.Fatalf("marshal metadata summary: %v", err)
	}
	if strings.Contains(string(raw), "user:pass") || strings.Contains(string(raw), "tok:secret") {
		t.Fatalf("credentials leaked in projected metadata: %s", raw)
	}
}

func TestPlatformResourceMirrorMatchesSDKStruct(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(thisFile)
	localStructs := parseStructJSONTags(t, filepath.Join(dir, "build_platform.go"))
	cmd := exec.Command("go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "github.com/eshu-hq/eshu-sdk/factschema")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("resolve eshu-sdk/factschema module dir: %v", err)
	}
	sdkPath := filepath.Join(strings.TrimSpace(string(out)), "kuberneteslive", "v1", "platform_resource.go")
	sdkStructs := parseStructJSONTags(t, sdkPath)

	pairs := [][2]string{
		{"PlatformResource", "PlatformResource"},
		{"platformResourceArgoCDSummary", "PlatformResourceArgoCDSummary"},
		{"PlatformResourceCrossplaneSummary", "PlatformResourceCrossplaneSummary"},
		{"platformResourceKarpenterSummary", "PlatformResourceKarpenterSummary"},
		{"platformResourceGrafanaSummary", "PlatformResourceGrafanaSummary"},
	}
	for _, pair := range pairs {
		got, ok := localStructs[pair[0]]
		if !ok {
			t.Fatalf("local struct %s not found in build_platform.go", pair[0])
		}
		want, ok := sdkStructs[pair[1]]
		if !ok {
			t.Fatalf("SDK struct %s not found in %s", pair[1], sdkPath)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("mirror struct %s drifted from SDK %s:\n got: %v\nwant: %v", pair[0], pair[1], got, want)
		}
	}
}

func parseStructJSONTags(t *testing.T, path string) map[string][]string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	out := make(map[string][]string)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			var fields []string
			for _, f := range st.Fields.List {
				if len(f.Names) == 0 || f.Tag == nil {
					continue
				}
				unquoted, err := strconv.Unquote(f.Tag.Value)
				if err != nil {
					t.Fatalf("unquote tag on %s.%s: %v", ts.Name.Name, f.Names[0].Name, err)
				}
				jsonTag := reflect.StructTag(unquoted).Get("json")
				fields = append(fields, f.Names[0].Name+":"+jsonTag)
			}
			out[ts.Name.Name] = fields
		}
	}
	return out
}
