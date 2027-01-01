// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestCompileFailsClosed(t *testing.T) {
	t.Parallel()
	p, _ := pilotPack(t)
	digest, _ := p.Digest()
	cases := map[string]struct {
		mutate func(*Entry)
		src    Source
		want   error
	}{
		"digest mismatch":   {func(e *Entry) { e.Digest = "sha256:00" }, SourceEmbedded, ErrDigestMismatch},
		"external no pin":   {func(e *Entry) {}, SourceExternal, ErrDigestRequired},
		"unknown lane":      {func(e *Entry) { e.WorkerLane = "reducer-nope" }, SourceEmbedded, ErrManifest},
		"unknown phase":     {func(e *Entry) { e.ReadinessPhase = "nope" }, SourceEmbedded, ErrManifest},
		"half readiness":    {func(e *Entry) { e.ReadinessKeyspace = "" }, SourceEmbedded, ErrManifest},
		"ungranted label":   {func(e *Entry) { e.Grants.Labels = nil }, SourceEmbedded, ErrGrant},
		"ungranted edge":    {func(e *Entry) { e.Grants.EdgeTypes = nil }, SourceEmbedded, ErrGrant},
		"unregistered edge": {func(e *Entry) { e.Grants.EdgeTypes = []string{"LOGS_TO"}; e.Edges = nil }, SourceEmbedded, ErrGrant},
		"unregistered label": {func(e *Entry) {
			e.Edges["LOGS_TO"] = EdgeBinding{SourceLabel: "Nope", SourceKey: "uid", TargetLabel: "CloudResource", TargetKey: "uid"}
		}, SourceEmbedded, ErrGrant},
	}
	for name, tc := range cases {
		e := pilotEntry()
		tc.mutate(&e)
		if tc.src == SourceExternal {
			e.Digest = ""
		}
		if _, err := Compile(p, e, tc.src); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	e := pilotEntry()
	e.Digest = digest
	if _, err := Compile(p, e, SourceExternal); err != nil {
		t.Fatalf("pinned external pack: %v", err)
	}
}

func TestHandlerDoesNotWriteWhenNothingIsAdmitted(t *testing.T) {
	t.Parallel()
	w := &fakeWriters{}
	// The logging target names a bucket that does not exist: no edge.
	r := &fakeReader{envs: []facts.Envelope{bucket("f-a", "a", "arn:a", "ghost")}}
	if _, err := newHandler(t, r, w).Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatal(err)
	}
	if len(w.edgeRows) != 0 {
		t.Fatalf("wrote %v for an unmatched target", w.edgeRows)
	}
	if len(w.admitted) == 0 {
		t.Fatal("the non-admitted decision was not routed through admission")
	}
	for _, d := range w.admitted {
		if d.Decision.CanonicalWrite.Eligible {
			t.Fatal("a non-admitted decision was marked canonical-write eligible")
		}
	}
}

func writeExternal(t *testing.T, pinned bool) string {
	t.Helper()
	dir := t.TempDir()
	p, data := pilotPack(t)
	if err := os.WriteFile(filepath.Join(dir, "s3.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	digest, _ := p.Digest()
	if !pinned {
		digest = ""
	}
	manifest := fmt.Sprintf(`api_version: rule-pack-manifest/v1
packs:
  - file: s3.yaml
    digest: %q
    domain: rp_s3_logs_to
    worker_lane: reducer-cloud-infra
    grants: {labels: [CloudResource], edge_types: [LOGS_TO]}
    edges:
      LOGS_TO: {source_label: CloudResource, source_key: uid, target_label: CloudResource, target_key: uid}
`, digest)
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoadExternalAcceptsPinnedPackAndRejectsUnpinned(t *testing.T) {
	t.Parallel()
	packs, err := LoadExternal(writeExternal(t, true))
	if err != nil || len(packs) != 1 || packs[0].Source != SourceExternal {
		t.Fatalf("pinned load = %v, %v", packs, err)
	}
	if _, err := LoadExternal(writeExternal(t, false)); !errors.Is(err, ErrDigestRequired) {
		t.Fatalf("unpinned load err = %v, want ErrDigestRequired", err)
	}
}

func TestLoadExternalRejectsTamperedOversizedSymlinkedAndTraversingPacks(t *testing.T) {
	t.Parallel()
	// Each case owns its directory, so one skipped case (symlinks unavailable)
	// never hides the others.
	t.Run("tampered", func(t *testing.T) {
		t.Parallel()
		dir := writeExternal(t, true)
		if err := os.WriteFile(filepath.Join(dir, "s3.yaml"), []byte(strings.Replace(mustRead(t, filepath.Join(dir, "s3.yaml")), "0.92", "0.95", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadExternal(dir); !errors.Is(err, ErrDigestMismatch) {
			t.Fatalf("tampered pack err = %v, want ErrDigestMismatch", err)
		}
	})

	t.Run("oversized", func(t *testing.T) {
		t.Parallel()
		big := writeExternal(t, true)
		if err := os.WriteFile(filepath.Join(big, "s3.yaml"), []byte(strings.Repeat("#", MaxPackFileBytes+1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadExternal(big); !errors.Is(err, ErrManifest) {
			t.Fatalf("oversized pack err = %v, want ErrManifest", err)
		}
	})

	t.Run("symlinked", func(t *testing.T) {
		t.Parallel()
		linked := writeExternal(t, true)
		outside := filepath.Join(t.TempDir(), "outside.yaml")
		if err := os.WriteFile(outside, []byte(mustRead(t, filepath.Join(linked, "s3.yaml"))), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(linked, "s3.yaml")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(linked, "s3.yaml")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := LoadExternal(linked); err == nil {
			t.Fatal("symlinked pack accepted")
		}
	})

	t.Run("traversing", func(t *testing.T) {
		t.Parallel()
		trav := writeExternal(t, true)
		m := mustRead(t, filepath.Join(trav, ManifestFileName))
		if err := os.WriteFile(filepath.Join(trav, ManifestFileName), []byte(strings.Replace(m, "file: s3.yaml", "file: ../s3.yaml", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadExternal(trav); !errors.Is(err, ErrManifest) {
			t.Fatalf("traversal err = %v, want ErrManifest", err)
		}
	})
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLoadEmbeddedEmptyAndPopulated(t *testing.T) {
	t.Parallel()
	if packs, err := LoadEmbedded(fstest.MapFS{"doc.go": {Data: []byte("x")}}); err != nil || len(packs) != 0 {
		t.Fatalf("empty bundle = %v, %v", packs, err)
	}
	_, data := pilotPack(t)
	fsys := fstest.MapFS{
		"aws/s3.yaml": {Data: data},
		ManifestFileName: {Data: []byte(`api_version: rule-pack-manifest/v1
packs:
  - file: aws/s3.yaml
    domain: rp_s3_logs_to
    worker_lane: reducer-cloud-infra
    grants: {labels: [CloudResource], edge_types: [LOGS_TO]}
    edges:
      LOGS_TO: {source_label: CloudResource, source_key: uid, target_label: CloudResource, target_key: uid}
`)},
	}
	packs, err := LoadEmbedded(fsys)
	if err != nil || len(packs) != 1 || packs[0].Source != SourceEmbedded || packs[0].Digest == "" {
		t.Fatalf("embedded load = %v, %v", packs, err)
	}
}

func TestRegisterDomainsDrivesDomainAndLane(t *testing.T) {
	cp := pilotCompiled(t)
	cp.Domain = "rp_register_test"
	undo, err := RegisterDomains([]CompiledPack{cp})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(undo)
	if err := cp.Domain.Validate(); err != nil {
		t.Fatalf("registered domain invalid: %v", err)
	}
	if err := cp.DomainDefinition().Validate(); err != nil {
		t.Fatalf("definition invalid: %v", err)
	}
	bad := cp
	bad.WorkerLane = "reducer-nope"
	if _, err := RegisterDomains([]CompiledPack{bad}); err == nil {
		t.Fatal("unknown lane registered")
	}
}

// TestRegisterDomainsRollsBackOnFailure proves one bad pack leaves no earlier
// pack registered, and that undo removes a successful registration.
func TestRegisterDomainsRollsBackOnFailure(t *testing.T) {
	good := pilotCompiled(t)
	good.Domain = "rp_rollback_good"
	bad := pilotCompiled(t)
	bad.Domain = "rp_rollback_bad"
	bad.WorkerLane = "reducer-nope"
	undo, err := RegisterDomains([]CompiledPack{good, bad})
	if err == nil {
		undo()
		t.Fatal("a pack with an unknown lane registered")
	}
	if undo != nil {
		t.Fatal("a failed registration must not hand back an undo")
	}
	if _, ok := contractdomain.RulePackLane(good.Domain); ok {
		t.Fatal("the first pack stayed registered after the second failed")
	}

	undo, err = RegisterDomains([]CompiledPack{good})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := contractdomain.RulePackLane(good.Domain); !ok {
		t.Fatal("domain not registered")
	}
	undo()
	if _, ok := contractdomain.RulePackLane(good.Domain); ok {
		t.Fatal("undo left the domain registered")
	}
}

// TestCompilePublishPhaseFailsClosed proves publish_keyspace and publish_phase
// fail closed as ErrManifest: both or neither, a declared keyspace, and only
// canonical_nodes_committed. errors.Is pins the wrapped sentinel.
func TestCompilePublishPhaseFailsClosed(t *testing.T) {
	t.Parallel()
	p, _ := pilotPack(t)
	cases := map[string]func(*Entry){
		"keyspace without phase": func(e *Entry) {
			e.PublishKeyspace = string(phase.KeyspaceCloudResourceUID)
		},
		"phase without keyspace": func(e *Entry) {
			e.PublishPhase = string(phase.PhaseCanonicalNodesCommitted)
		},
		"unknown publish keyspace": func(e *Entry) {
			e.PublishKeyspace = "not_a_keyspace"
			e.PublishPhase = string(phase.PhaseCanonicalNodesCommitted)
		},
		"unsupported publish phase": func(e *Entry) {
			e.PublishKeyspace = string(phase.KeyspaceCloudResourceUID)
			e.PublishPhase = "nodes_projected"
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := pilotEntry()
			mutate(&e)
			if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrManifest) {
				t.Fatalf("%s: err = %v, want ErrManifest", name, err)
			}
		})
	}

	e := pilotEntry()
	e.PublishKeyspace = string(phase.KeyspaceCloudResourceUID)
	e.PublishPhase = string(phase.PhaseCanonicalNodesCommitted)
	cp, err := Compile(p, e, SourceEmbedded)
	if err != nil {
		t.Fatalf("valid publish pair: %v", err)
	}
	if cp.PublishKeyspace != phase.KeyspaceCloudResourceUID || cp.PublishPhase != phase.PhaseCanonicalNodesCommitted {
		t.Fatalf("compiled publish = %s/%s", cp.PublishKeyspace, cp.PublishPhase)
	}
}

// TestCompileRejectsBlankDomainAsManifestError proves a manifest entry with no
// domain fails with ErrManifest, not a generic error.
func TestCompileRejectsBlankDomainAsManifestError(t *testing.T) {
	t.Parallel()
	p, _ := pilotPack(t)
	e := pilotEntry()
	e.Domain = "  "
	if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrManifest) {
		t.Fatalf("blank domain: err = %v, want ErrManifest", err)
	}
}

func TestCompileAndCoercePropertyTypesFailClosed(t *testing.T) {
	t.Parallel()

	p, _ := pilotPack(t)
	litMode := "name"
	p.Outputs[0].Properties = map[string]pack.Expr{
		"resolution_mode": {Literal: &litMode},
	}
	for name, types := range map[string]map[string]PropertyType{
		"unsupported type":    {"resolution_mode": PropertyType("float")},
		"undeclared property": {"does_not_exist": PropertyTypeBool},
	} {
		t.Run("compile/"+name, func(t *testing.T) {
			t.Parallel()
			e := pilotEntry()
			e.PropertyTypes = types
			if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrManifest) {
				t.Fatalf("Compile(%s) err = %v, want ErrManifest", name, err)
			}
		})
	}

	e := pilotEntry()
	e.PropertyTypes = map[string]PropertyType{"resolution_mode": PropertyTypeString}
	cp, err := Compile(p, e, SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile valid property_types: %v", err)
	}
	if cp.PropertyTypes["resolution_mode"] != PropertyTypeString {
		t.Fatalf("PropertyTypes = %v, want resolution_mode=string", cp.PropertyTypes)
	}

	// Verify strict coercion for every supported type and fail-closed on bad text.
	types := map[string]PropertyType{
		"flag":   PropertyTypeBool,
		"count":  PropertyTypeInt,
		"items":  PropertyTypeStringList,
		"label":  PropertyTypeString,
		"broken": PropertyType("float"),
	}
	if got, err := coercePropertyValue("flag", "true", types); err != nil || got != true {
		t.Fatalf("bool true: got=%#v err=%v", got, err)
	}
	if got, err := coercePropertyValue("flag", "false", types); err != nil || got != false {
		t.Fatalf("bool false: got=%#v err=%v", got, err)
	}
	for _, bad := range []string{"1", "yes", "TRUE", ""} {
		if _, err := coercePropertyValue("flag", bad, types); err == nil {
			t.Errorf("bool(%q) succeeded, want error", bad)
		}
	}
	if got, err := coercePropertyValue("count", "42", types); err != nil || got != int64(42) {
		t.Fatalf("int 42: got=%#v (%T) err=%v", got, got, err)
	}
	if _, err := coercePropertyValue("count", "not-an-int", types); !errors.Is(err, strconv.ErrSyntax) {
		t.Fatalf("int(not-an-int) err = %v, want wrapped strconv.ErrSyntax", err)
	}
	if got, err := coercePropertyValue("items", "vol-1,vol-2", types); err != nil {
		t.Fatalf("string_list: err=%v", err)
	} else if list, ok := got.([]string); !ok || len(list) != 2 || list[0] != "vol-1" || list[1] != "vol-2" {
		t.Fatalf("string_list = %#v (%T)", got, got)
	}
	if got, err := coercePropertyValue("items", "", types); err != nil {
		t.Fatalf("empty string_list: err=%v", err)
	} else if list, ok := got.([]string); !ok || len(list) != 0 {
		t.Fatalf("empty string_list = %#v (%T)", got, got)
	}
	if got, err := coercePropertyValue("label", "abc", types); err != nil || got != "abc" {
		t.Fatalf("string: got=%#v err=%v", got, err)
	}
	if got, err := coercePropertyValue("untyped", "raw", types); err != nil || got != "raw" {
		t.Fatalf("untyped: got=%#v err=%v", got, err)
	}
	if _, err := coercePropertyValue("broken", "1.5", types); err == nil {
		t.Fatal("unsupported type succeeded, want error")
	}

	// Prove Handler fails closed when an edge or node property fails coercion.
	eBad := pilotEntry()
	eBad.PropertyTypes = map[string]PropertyType{"resolution_mode": PropertyTypeBool}
	cpBad, err := Compile(p, eBad, SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	w := &fakeWriters{}
	r := &fakeReader{envs: []facts.Envelope{
		bucket("f-a", "a", "arn:a", "b"),
		bucket("f-b", "b", "arn:b", ""),
	}}
	h := newHandler(t, r, w)
	h.Pack = cpBad
	if _, err := h.Handle(context.Background(), testIntent(1)); err == nil {
		t.Fatal("Handler succeeded with non-bool value for bool property, want error")
	}
	if len(w.edgeRows) != 0 {
		t.Fatalf("wrote %d edge batches despite coercion failure", len(w.edgeRows))
	}
}

func TestCompileAdoptLegacyAndRequireEdgeEndpointsFailClosed(t *testing.T) {
	t.Parallel()

	p, _ := pilotPack(t)
	digest, _ := p.Digest()
	cases := map[string]struct {
		mutate func(*Entry)
		src    Source
		want   error
	}{
		"external adopt_legacy_owner": {
			func(e *Entry) { e.Digest = digest; e.AdoptLegacyOwner = true },
			SourceExternal, ErrGrant,
		},
		"external adopt_unowned_stub_labels": {
			func(e *Entry) {
				e.Digest = digest
				e.AdoptUnownedStubLabels = []string{"CodeownerTeam"}
			},
			SourceExternal, ErrGrant,
		},
		"stub labels without adopt_legacy_owner": {
			func(e *Entry) {
				e.Grants.NodeLabels = []string{"CodeownerTeam"}
				e.AdoptUnownedStubLabels = []string{"CodeownerTeam"}
			},
			SourceEmbedded, ErrManifest,
		},
		"stub label not granted": {
			func(e *Entry) {
				e.AdoptLegacyOwner = true
				e.AdoptUnownedStubLabels = []string{"CodeownerTeam"}
			},
			SourceEmbedded, ErrGrant,
		},
		"stub label disallowed RuntimeDeclaration": {
			func(e *Entry) {
				e.AdoptLegacyOwner = true
				e.Grants.NodeLabels = []string{"RuntimeDeclaration"}
				e.AdoptUnownedStubLabels = []string{"RuntimeDeclaration"}
			},
			SourceEmbedded, ErrGrant,
		},
		"stub label disallowed ExternalPrincipal": {
			func(e *Entry) {
				e.AdoptLegacyOwner = true
				e.Grants.NodeLabels = []string{"ExternalPrincipal"}
				e.AdoptUnownedStubLabels = []string{"ExternalPrincipal"}
			},
			SourceEmbedded, ErrGrant,
		},
		"blank stub label": {
			func(e *Entry) {
				e.AdoptLegacyOwner = true
				e.Grants.NodeLabels = []string{"CodeownerTeam"}
				e.AdoptUnownedStubLabels = []string{"   "}
			},
			SourceEmbedded, ErrManifest,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := pilotEntry()
			tc.mutate(&e)
			if _, err := Compile(p, e, tc.src); !errors.Is(err, tc.want) {
				t.Fatalf("Compile(%s) err = %v, want %v", name, err, tc.want)
			}
		})
	}

	// Valid embedded CodeownerTeam stub opt-in succeeds.
	valid := pilotEntry()
	valid.AdoptLegacyOwner = true
	valid.Grants.NodeLabels = []string{"CodeownerTeam"}
	valid.AdoptUnownedStubLabels = []string{"CodeownerTeam"}
	valid.RequireEdgeEndpoints = true
	cp, err := Compile(p, valid, SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile(valid embedded opt-in) error = %v", err)
	}
	if !cp.AdoptLegacyOwner || len(cp.AdoptUnownedStubLabels) != 1 || cp.AdoptUnownedStubLabels[0] != "CodeownerTeam" || !cp.RequireEdgeEndpoints {
		t.Fatalf("unexpected compiled flags: adopt=%v stubs=%v reqEndpoints=%v", cp.AdoptLegacyOwner, cp.AdoptUnownedStubLabels, cp.RequireEdgeEndpoints)
	}

	// require_edge_endpoints on a pack with no edge outputs fails closed.
	findingOnly, _ := pilotPack(t)
	findingOnly.Outputs = []pack.Output{{
		Name: "f", Kind: pack.OutputFinding, Label: "test",
		ID: &pack.Expr{Ref: "key"}, TruthLevel: pack.TruthLevelDerived,
	}}
	findingOnly.Rules[len(findingOnly.Rules)-2].Emit = []string{"f"}
	fe := pilotEntry()
	fe.RequireEdgeEndpoints = true
	if _, err := Compile(findingOnly, fe, SourceEmbedded); !errors.Is(err, ErrManifest) {
		t.Fatalf("Compile(require_edge_endpoints without edge output) err = %v, want ErrManifest", err)
	}

	// preserve_foreign_target_owner on an edge whose target_label is not in grants.node_labels fails closed.
	badTarget := pilotEntry()
	badEdge := badTarget.Edges["LOGS_TO"]
	badEdge.PreserveForeignTargetOwner = true
	badTarget.Edges["LOGS_TO"] = badEdge
	if _, err := Compile(p, badTarget, SourceEmbedded); !errors.Is(err, ErrGrant) {
		t.Fatalf("Compile(preserve_foreign_target_owner without node_labels grant) err = %v, want ErrGrant", err)
	}

	// preserve_foreign_target_owner succeeds when target_label is granted in node_labels.
	goodTarget := badTarget
	goodTarget.Grants.NodeLabels = []string{"CloudResource"}
	cpTarget, err := Compile(p, goodTarget, SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile(preserve_foreign_target_owner with node_labels grant) err = %v", err)
	}
	if !cpTarget.Edges["LOGS_TO"].PreserveForeignTargetOwner {
		t.Fatal("compiled edge binding lost PreserveForeignTargetOwner=true")
	}
}
