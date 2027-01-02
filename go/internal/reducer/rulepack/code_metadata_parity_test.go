// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

type repoEdgeRetractCall struct {
	spec          generic.EdgeRepoRetractSpec
	repoIDs       []string
	pathsByRepoID map[string][]string
}

type repoNodeRetractCall struct {
	spec          generic.NodeRepoRetractSpec
	repoIDs       []string
	pathsByRepoID map[string][]string
}

type recordingRepoGraphWriters struct {
	recordingGraphWriters
	repoEdgeRetracts     []repoEdgeRetractCall
	repoEdgePathRetracts []repoEdgeRetractCall
	repoNodeRetracts     []repoNodeRetractCall
	repoNodePathRetracts []repoNodeRetractCall
}

func (w *recordingRepoGraphWriters) RetractEdgesByRepoIDs(_ context.Context, spec generic.EdgeRepoRetractSpec, repoIDs []string) error {
	if len(repoIDs) == 0 {
		return nil
	}
	w.events = append(w.events, "retract_repo:edge:"+spec.EdgeTypes[0])
	w.repoEdgeRetracts = append(w.repoEdgeRetracts, repoEdgeRetractCall{spec: spec, repoIDs: slices.Clone(repoIDs)})
	return nil
}

func (w *recordingRepoGraphWriters) RetractEdgesByTargetRepoPaths(_ context.Context, spec generic.EdgeRepoRetractSpec, pathsByRepoID map[string][]string) error {
	if len(pathsByRepoID) == 0 {
		return nil
	}
	w.events = append(w.events, "retract_repo_path:edge:"+spec.EdgeTypes[0])
	cp := make(map[string][]string, len(pathsByRepoID))
	for k, v := range pathsByRepoID {
		cp[k] = slices.Clone(v)
	}
	w.repoEdgePathRetracts = append(w.repoEdgePathRetracts, repoEdgeRetractCall{spec: spec, pathsByRepoID: cp})
	return nil
}

func (w *recordingRepoGraphWriters) RetractNodesByRepoIDs(_ context.Context, spec generic.NodeRepoRetractSpec, repoIDs []string) error {
	if len(repoIDs) == 0 {
		return nil
	}
	w.events = append(w.events, "retract_repo:node:"+spec.Label)
	w.repoNodeRetracts = append(w.repoNodeRetracts, repoNodeRetractCall{spec: spec, repoIDs: slices.Clone(repoIDs)})
	return nil
}

func (w *recordingRepoGraphWriters) RetractNodesByRepoPaths(_ context.Context, spec generic.NodeRepoRetractSpec, pathsByRepoID map[string][]string) error {
	if len(pathsByRepoID) == 0 {
		return nil
	}
	w.events = append(w.events, "retract_repo_path:node:"+spec.Label)
	cp := make(map[string][]string, len(pathsByRepoID))
	for k, v := range pathsByRepoID {
		cp[k] = slices.Clone(v)
	}
	w.repoNodePathRetracts = append(w.repoNodePathRetracts, repoNodeRetractCall{spec: spec, pathsByRepoID: cp})
	return nil
}

func codeEnvFact(scopeID, genID, id, kind string, p map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:           id,
		ScopeID:          scopeID,
		GenerationID:     genID,
		FactKind:         kind,
		SourceConfidence: facts.SourceConfidenceObserved,
		Payload:          p,
	}
}

func repoFact(scopeID, genID, id, repoID string, delta bool, changed, deleted []string) facts.Envelope {
	p := map[string]any{"repo_id": repoID, "graph_id": repoID}
	if delta {
		p["delta_generation"] = true
		p["delta_relative_paths"] = changed
		p["delta_deleted_relative_paths"] = deleted
	}
	return codeEnvFact(scopeID, genID, id, "repository", p)
}

func runtimeDeclFact(scopeID, genID, id, repoID, relPath string, line, order int, runtime, rawSpec, specKind string, extras map[string]any) facts.Envelope {
	p := map[string]any{
		"repo_id":       repoID,
		"relative_path": relPath,
		"scope_dir":     ".",
		"line_number":   line,
		"order_index":   order,
		"source_kind":   "tool_versions",
		"runtime":       runtime,
		"raw_spec":      rawSpec,
		"spec_kind":     specKind,
	}
	maps.Copy(p, extras)
	return codeEnvFact(scopeID, genID, id, "runtime_declaration.version", p)
}

func codeownersFact(scopeID, genID, id, repoID, sourcePath, pattern string, orderIndex int, owners []string) facts.Envelope {
	return codeEnvFact(scopeID, genID, id, "codeowners.ownership", map[string]any{
		"repo_id":     repoID,
		"source_path": sourcePath,
		"pattern":     pattern,
		"order_index": orderIndex,
		"owners":      owners,
	})
}

func TestBundledManifestLoadsCodeMetadataPacks(t *testing.T) {
	t.Parallel()

	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded(bundled.FS): %v", err)
	}
	byDomain := make(map[reducercontract.Domain]rulepack.CompiledPack, len(packs))
	for _, p := range packs {
		byDomain[p.Domain] = p
	}
	rd, ok := byDomain[reducercontract.DomainRuntimeDeclarationProjection]
	if !ok {
		t.Fatalf("missing bundled pack %s", reducercontract.DomainRuntimeDeclarationProjection)
	}
	if rd.WorkerLane != "reducer-correlation" {
		t.Errorf("runtime_declaration_projection lane = %q, want reducer-correlation", rd.WorkerLane)
	}
	if rd.EvidenceSource != "reducer/runtime_declaration" {
		t.Errorf("runtime_declaration_projection evidence_source = %q, want reducer/runtime_declaration", rd.EvidenceSource)
	}
	if rd.DeltaRetraction == nil || rd.DeltaRetraction.Mode != rulepack.DeltaRetractionRepoPathFenced {
		t.Fatalf("runtime_declaration_projection delta_retraction = %+v, want repo_path_fenced", rd.DeltaRetraction)
	}
	if !rd.AdoptLegacyOwner || len(rd.AdoptUnownedStubLabels) != 0 || !rd.RequireEdgeEndpoints || !rd.Edges["DECLARES_RUNTIME"].PreserveForeignTargetOwner {
		t.Fatalf("runtime_declaration_projection flags = adopt:%v stubs:%v reqEndpoints:%v preserveTarget:%v, want true/empty/true/true",
			rd.AdoptLegacyOwner, rd.AdoptUnownedStubLabels, rd.RequireEdgeEndpoints, rd.Edges["DECLARES_RUNTIME"].PreserveForeignTargetOwner)
	}

	co, ok := byDomain[reducercontract.DomainCodeownersOwnership]
	if !ok {
		t.Fatalf("missing bundled pack %s", reducercontract.DomainCodeownersOwnership)
	}
	if co.WorkerLane != "reducer-code-search" {
		t.Errorf("codeowners_ownership lane = %q, want reducer-code-search", co.WorkerLane)
	}
	if co.EvidenceSource != "reducer/codeowners" {
		t.Errorf("codeowners_ownership evidence_source = %q, want reducer/codeowners", co.EvidenceSource)
	}
	if co.DeltaRetraction == nil || co.DeltaRetraction.Mode != rulepack.DeltaRetractionCandidatePathsWholeRepo {
		t.Fatalf("codeowners_ownership delta_retraction = %+v, want candidate_paths_whole_repo", co.DeltaRetraction)
	}
	if !co.AdoptLegacyOwner || !slices.Equal(co.AdoptUnownedStubLabels, []string{"CodeownerTeam"}) || !co.RequireEdgeEndpoints {
		t.Fatalf("codeowners_ownership flags = adopt:%v stubs:%v reqEndpoints:%v, want true/[CodeownerTeam]/true",
			co.AdoptLegacyOwner, co.AdoptUnownedStubLabels, co.RequireEdgeEndpoints)
	}
	// The legacy-adoption opt-in set is pinned exactly: each pack succeeds a
	// retired Go writer with the same evidence_source, so any change to this set
	// is a reviewed diff. Only codeowners_ownership may adopt unowned stubs.
	wantAdopt := []reducercontract.Domain{
		reducercontract.DomainCodeownersOwnership,
		reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization,
		reducercontract.DomainEC2InstanceIdentityMaterialization,
		reducercontract.DomainEC2UsesProfileMaterialization,
		reducercontract.DomainIAMCanAssumeMaterialization,
		reducercontract.DomainIAMInstanceProfileRoleMaterialization,
		reducercontract.DomainRDSPostureMaterialization,
		reducercontract.DomainRuntimeDeclarationProjection,
		reducercontract.DomainS3ExternalPrincipalGrantMaterialization,
		reducercontract.DomainS3InternetExposureMaterialization,
		reducercontract.DomainS3LogsToMaterialization,
		reducercontract.DomainSecurityGroupCidrMaterialization,
		reducercontract.DomainSecurityGroupRuleMaterialization,
	}
	var gotAdopt []reducercontract.Domain
	for _, p := range packs {
		if p.AdoptLegacyOwner {
			gotAdopt = append(gotAdopt, p.Domain)
		}
		if len(p.AdoptUnownedStubLabels) != 0 && p.Domain != reducercontract.DomainCodeownersOwnership {
			t.Errorf("pack %s unexpectedly adopts unowned stubs %v", p.Domain, p.AdoptUnownedStubLabels)
		}
	}
	slices.Sort(gotAdopt)
	slices.Sort(wantAdopt)
	if !slices.Equal(gotAdopt, wantAdopt) {
		t.Errorf("adopt_legacy_owner packs = %v, want %v", gotAdopt, wantAdopt)
	}
}

func TestBundledRuntimeDeclarationProjectionParity(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	envs := []facts.Envelope{
		repoFact("scope-1", "gen-2", "repo-1", "repository:r1", false, nil, nil),
		runtimeDeclFact("scope-1", "gen-2", "rd-exact", "repository:r1", ".tool-versions", 1, 0, "node", "20.11.1", "exact", map[string]any{
			"tool_name": "nodejs", "version_major": 20, "version_minor": 11, "version_patch": 1,
		}),
		runtimeDeclFact("scope-1", "gen-2", "rd-range", "repository:r1", "pyproject.toml", 12, 0, "python", ">=3.11,<3.13", "range", map[string]any{
			"range_lower": "3.11", "range_upper": "3.13",
			"range_lower_major": 3, "range_upper_major": 3,
			"range_lower_inclusive": true, "range_upper_inclusive": false,
		}),
		// Duplicate 5-key identity collapses deterministically without ErrIntentCollision.
		runtimeDeclFact("scope-1", "gen-2", "rd-exact-dup", "repository:r1", ".tool-versions", 1, 0, "node", "20.11.1", "exact", map[string]any{
			"version_major": 20,
		}),
		// Negative version_major (-1 sentinel, #9147) must be rejected, never written.
		runtimeDeclFact("scope-1", "gen-2", "rd-neg-major", "repository:r1", ".nvmrc", 1, 0, "node", "20", "exact", map[string]any{
			"version_major": -1,
		}),
		// Negative version_patch must also be rejected.
		runtimeDeclFact("scope-1", "gen-2", "rd-neg-patch", "repository:r1", ".ruby-version", 1, 0, "ruby", "3.3.0", "exact", map[string]any{
			"version_major": 3, "version_minor": 3, "version_patch": -7,
		}),
	}
	w := &recordingRepoGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Nodes: w, Edges: w, AdmissionWriter: w}
	res, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-rd-1", ScopeID: "scope-1", GenerationID: "gen-2", Domain: cp.Domain, AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", res.Status)
	}
	// Whole-repo retract ran edge-before-node with legacy adoption enabled.
	if len(w.repoEdgeRetracts) != 1 || !slices.Equal(w.repoEdgeRetracts[0].repoIDs, []string{"repository:r1"}) || !w.repoEdgeRetracts[0].spec.AdoptLegacyUnpackedOwner {
		t.Fatalf("repoEdgeRetracts = %+v", w.repoEdgeRetracts)
	}
	if len(w.repoNodeRetracts) != 1 || !slices.Equal(w.repoNodeRetracts[0].repoIDs, []string{"repository:r1"}) || !w.repoNodeRetracts[0].spec.OrphanOnly || !w.repoNodeRetracts[0].spec.AdoptLegacyUnpackedOwner {
		t.Fatalf("repoNodeRetracts = %+v", w.repoNodeRetracts)
	}
	if len(w.nodeSpecs) != 1 || !w.nodeSpecs[0].AdoptLegacyUnpackedOwner || w.nodeSpecs[0].AdoptUnownedStubOwner {
		t.Fatalf("nodeSpecs = %+v, want AdoptLegacyUnpackedOwner=true and AdoptUnownedStubOwner=false", w.nodeSpecs)
	}
	wantKeys := []string{"repo_id", "relative_path", "line_number", "runtime", "order_index"}
	if !slices.Equal(w.nodeSpecs[0].IdentityKeys, wantKeys) {
		t.Fatalf("node IdentityKeys = %v, want %v", w.nodeSpecs[0].IdentityKeys, wantKeys)
	}
	if len(w.nodeRows[0]) != 2 {
		t.Fatalf("node rows = %d, want 2 (rd-exact + rd-range only); rows=%+v", len(w.nodeRows[0]), w.nodeRows[0])
	}
	byPath := map[string]map[string]any{}
	for _, row := range w.nodeRows[0] {
		byPath[row["relative_path"].(string)] = row
	}
	exact := byPath[".tool-versions"]
	if exact["line_number"] != int64(1) || exact["order_index"] != int64(0) || exact["version_major"] != int64(20) || exact["version_minor"] != int64(11) || exact["version_patch"] != int64(1) || exact["tool_name"] != "nodejs" {
		t.Fatalf("exact node row mismatch: %+v", exact)
	}
	rng := byPath["pyproject.toml"]
	if rng["line_number"] != int64(12) || rng["range_lower_major"] != int64(3) || rng["range_lower_inclusive"] != true || rng["range_upper_inclusive"] != false {
		t.Fatalf("range node row mismatch: %+v", rng)
	}
	if _, hasMajor := rng["version_major"]; hasMajor {
		t.Fatalf("absent version_major must stay omitted/nil, got %v", rng["version_major"])
	}
	if len(w.edgeSpecs) != 1 || !slices.Equal(w.edgeSpecs[0].TargetIdentityKeys, wantKeys) ||
		!w.edgeSpecs[0].PreserveForeignOwner || !w.edgeSpecs[0].AdoptLegacyUnpackedOwner || !w.edgeSpecs[0].PreserveForeignTargetOwner {
		t.Fatalf("edgeSpecs = %+v, want PreserveForeignOwner/AdoptLegacyUnpackedOwner/PreserveForeignTargetOwner all true", w.edgeSpecs)
	}
	if len(w.edgeRows[0]) != 2 {
		t.Fatalf("edge rows = %d, want 2", len(w.edgeRows[0]))
	}
	for _, er := range w.edgeRows[0] {
		if _, ok := er["target_line_number"].(int64); !ok {
			t.Fatalf("target_line_number must be int64, got %T (%v)", er["target_line_number"], er["target_line_number"])
		}
		if _, ok := er["target_order_index"].(int64); !ok {
			t.Fatalf("target_order_index must be int64, got %T (%v)", er["target_order_index"], er["target_order_index"])
		}
	}
	// Determinism check: reversed input order produces identical node & edge rows.
	rev := slices.Clone(envs)
	slices.Reverse(rev)
	w2 := &recordingRepoGraphWriters{}
	h2 := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: rev}, Nodes: w2, Edges: w2, AdmissionWriter: w2}
	if _, err := h2.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-rd-2", ScopeID: "scope-1", GenerationID: "gen-2", Domain: cp.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("reversed Handle: %v", err)
	}
	if !reflect.DeepEqual(w.nodeRows, w2.nodeRows) || !reflect.DeepEqual(w.edgeRows, w2.edgeRows) {
		t.Fatalf("non-deterministic output across input permutation:\nforward nodes=%+v\nreverse nodes=%+v", w.nodeRows, w2.nodeRows)
	}
}

func TestBundledRuntimeDeclarationDeltaPathFencedRetraction(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	envs := []facts.Envelope{
		repoFact("scope-1", "gen-3", "repo-1", "repository:r1", true, []string{".nvmrc"}, []string{".python-version"}),
		repoFact("scope-1", "gen-3", "repo-2", "repository:r2", true, []string{"README.md"}, nil),
		runtimeDeclFact("scope-1", "gen-3", "rd-1", "repository:r1", ".nvmrc", 1, 0, "node", "22", "exact", map[string]any{"version_major": 22}),
	}
	w := &recordingRepoGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Nodes: w, Edges: w, AdmissionWriter: w}
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-rd-delta", ScopeID: "scope-1", GenerationID: "gen-3", Domain: cp.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(w.repoEdgeRetracts) != 0 || len(w.repoNodeRetracts) != 0 {
		t.Fatalf("delta generation must not run whole-repo retract: edge=%+v node=%+v", w.repoEdgeRetracts, w.repoNodeRetracts)
	}
	if len(w.repoEdgePathRetracts) != 1 || len(w.repoNodePathRetracts) != 1 {
		t.Fatalf("expected 1 path-fenced edge + 1 path-fenced node retract: edge=%+v node=%+v", w.repoEdgePathRetracts, w.repoNodePathRetracts)
	}
	wantPaths := map[string][]string{
		"repository:r1": {".nvmrc", ".python-version"},
		"repository:r2": {"README.md"},
	}
	if !reflect.DeepEqual(w.repoEdgePathRetracts[0].pathsByRepoID, wantPaths) {
		t.Fatalf("edge delta paths = %+v, want %+v", w.repoEdgePathRetracts[0].pathsByRepoID, wantPaths)
	}
	if !reflect.DeepEqual(w.repoNodePathRetracts[0].pathsByRepoID, wantPaths) {
		t.Fatalf("node delta paths = %+v, want %+v", w.repoNodePathRetracts[0].pathsByRepoID, wantPaths)
	}
	wantOrder := []string{"retract_repo_path:edge:DECLARES_RUNTIME", "retract_repo_path:node:RuntimeDeclaration", "write:node:RuntimeDeclaration", "write:edge:DECLARES_RUNTIME"}
	if !slices.Equal(w.events, wantOrder) {
		t.Fatalf("event order = %v, want %v", w.events, wantOrder)
	}
}

func TestBundledCodeownersOwnershipParityAndMaxOrderIndex(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainCodeownersOwnership)
	envs := []facts.Envelope{
		repoFact("scope-1", "gen-2", "repo-1", "repository:r1", false, nil, nil),
		// Two rules for the SAME (repo, source_path, pattern, owner) -> last-match-wins max order_index = 5.
		codeownersFact("scope-1", "gen-2", "co-1", "repository:r1", ".github/CODEOWNERS", "*.go", 1, []string{"@org/platform", "@org/core"}),
		codeownersFact("scope-1", "gen-2", "co-2", "repository:r1", ".github/CODEOWNERS", "*.go", 5, []string{"@org/platform"}),
		// Parallel rule for the SAME owner (@org/platform) with a DIFFERENT pattern (*.md).
		codeownersFact("scope-1", "gen-2", "co-3", "repository:r1", ".github/CODEOWNERS", "*.md", 2, []string{"@org/platform"}),
		// Invalid negative order_index must be rejected.
		codeownersFact("scope-1", "gen-2", "co-bad", "repository:r1", ".github/CODEOWNERS", "*.txt", -1, []string{"@org/bad"}),
	}
	w := &recordingRepoGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Nodes: w, Edges: w, AdmissionWriter: w}
	res, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-co-1", ScopeID: "scope-1", GenerationID: "gen-2", Domain: cp.Domain, AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", res.Status)
	}
	if len(w.nodeSpecs) != 1 || !w.nodeSpecs[0].AdoptLegacyUnpackedOwner || !w.nodeSpecs[0].AdoptUnownedStubOwner {
		t.Fatalf("CodeownerTeam nodeSpecs = %+v, want AdoptLegacyUnpackedOwner=true and AdoptUnownedStubOwner=true", w.nodeSpecs)
	}
	if len(w.nodeRows) != 1 || len(w.nodeRows[0]) != 2 {
		t.Fatalf("CodeownerTeam node rows = %+v, want 2 deduplicated teams (@org/core, @org/platform)", w.nodeRows)
	}
	if len(w.edgeSpecs) != 1 || !slices.Equal(w.edgeSpecs[0].RelationshipIdentityKeys, []string{"pattern", "source_path"}) ||
		!w.edgeSpecs[0].PreserveForeignOwner || !w.edgeSpecs[0].AdoptLegacyUnpackedOwner || w.edgeSpecs[0].PreserveForeignTargetOwner {
		t.Fatalf("edgeSpecs = %+v, want [pattern source_path] with PreserveForeignOwner=true, AdoptLegacyUnpackedOwner=true, PreserveForeignTargetOwner=false", w.edgeSpecs)
	}
	if len(w.edgeRows) != 1 || len(w.edgeRows[0]) != 3 {
		t.Fatalf("DECLARES_CODEOWNER edge rows = %+v, want 3 parallel edges", w.edgeRows)
	}
	orders := map[string]int64{}
	for _, row := range w.edgeRows[0] {
		key := row["target_ref"].(string) + "|" + row["pattern"].(string)
		orders[key] = row["order_index"].(int64)
	}
	wantOrders := map[string]int64{
		"@org/platform|*.go": 5, // max(1, 5) last-match-wins
		"@org/core|*.go":     1,
		"@org/platform|*.md": 2,
	}
	if !reflect.DeepEqual(orders, wantOrders) {
		t.Fatalf("edge order_index map = %+v, want %+v", orders, wantOrders)
	}
	// Determinism across reversed input order.
	rev := slices.Clone(envs)
	slices.Reverse(rev)
	w2 := &recordingRepoGraphWriters{}
	h2 := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: rev}, Nodes: w2, Edges: w2, AdmissionWriter: w2}
	if _, err := h2.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-co-2", ScopeID: "scope-1", GenerationID: "gen-2", Domain: cp.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("reversed Handle: %v", err)
	}
	if !reflect.DeepEqual(w.nodeRows, w2.nodeRows) || !reflect.DeepEqual(w.edgeRows, w2.edgeRows) {
		t.Fatalf("non-deterministic codeowners output:\nforward=%+v\nreverse=%+v", w.edgeRows, w2.edgeRows)
	}
}

func TestBundledCodeownersDeltaCandidatePathRetraction(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainCodeownersOwnership)

	t.Run("non-candidate delta preserves existing edges", func(t *testing.T) {
		t.Parallel()
		w := &recordingRepoGraphWriters{}
		h := rulepack.Handler{
			Pack:            cp,
			Reader:          &recordingReader{envs: []facts.Envelope{repoFact("scope-1", "gen-3", "repo-1", "repository:r1", true, []string{"README.md"}, nil)}},
			Nodes:           w,
			Edges:           w,
			AdmissionWriter: w,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-co-noop", ScopeID: "scope-1", GenerationID: "gen-3", Domain: cp.Domain, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if len(w.repoEdgeRetracts) != 0 || len(w.edgeRetracts) != 0 || len(w.nodeRetracts) != 0 {
			t.Fatalf("unrelated file delta must not retract codeowners: events=%v", w.events)
		}
	})

	t.Run("candidate path deletion sweeps whole repository", func(t *testing.T) {
		t.Parallel()
		w := &recordingRepoGraphWriters{}
		h := rulepack.Handler{
			Pack:            cp,
			Reader:          &recordingReader{envs: []facts.Envelope{repoFact("scope-1", "gen-4", "repo-1", "repository:r1", true, nil, []string{".github/CODEOWNERS"})}},
			Nodes:           w,
			Edges:           w,
			AdmissionWriter: w,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-co-del", ScopeID: "scope-1", GenerationID: "gen-4", Domain: cp.Domain, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if len(w.repoEdgeRetracts) != 1 || !slices.Equal(w.repoEdgeRetracts[0].repoIDs, []string{"repository:r1"}) {
			t.Fatalf("expected whole-repo edge retract on CODEOWNERS deletion: %+v", w.repoEdgeRetracts)
		}
		if len(w.nodeRetracts) != 1 || !w.nodeRetracts[0].OrphanOnly {
			t.Fatalf("expected orphan-only CodeownerTeam retract after edge retract: %+v", w.nodeRetracts)
		}
	})
}

// bareEdgeWriter satisfies EdgeWriter + RepoEdgeRetracter but deliberately
// omits CountedEdgeWriter to prove require_edge_endpoints fails closed.
type bareEdgeWriter struct {
	inner *recordingRepoGraphWriters
}

func (b bareEdgeWriter) WriteEdges(ctx context.Context, spec generic.EdgeWriteSpec, rows []map[string]any, prov generic.Provenance) error {
	return b.inner.WriteEdges(ctx, spec, rows, prov)
}

func (b bareEdgeWriter) RetractEdges(ctx context.Context, spec generic.EdgeRetractSpec) error {
	return b.inner.RetractEdges(ctx, spec)
}

func (b bareEdgeWriter) RetractEdgesByRepoIDs(ctx context.Context, spec generic.EdgeRepoRetractSpec, repoIDs []string) error {
	return b.inner.RetractEdgesByRepoIDs(ctx, spec, repoIDs)
}

func (b bareEdgeWriter) RetractEdgesByTargetRepoPaths(ctx context.Context, spec generic.EdgeRepoRetractSpec, pathsByRepoID map[string][]string) error {
	return b.inner.RetractEdgesByTargetRepoPaths(ctx, spec, pathsByRepoID)
}

func TestCodeMetadataPacksDeferWhenRepositoryEndpointMissing(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		domain reducercontract.Domain
		envs   []facts.Envelope
	}{
		{
			name:   "runtime_declaration_projection",
			domain: reducercontract.DomainRuntimeDeclarationProjection,
			envs: []facts.Envelope{
				repoFact("scope-1", "gen-1", "r1", "repository:missing", false, nil, nil),
				runtimeDeclFact("scope-1", "gen-1", "rd1", "repository:missing", ".nvmrc", 1, 0, "node", "20", "exact", map[string]any{"version_major": 20}),
			},
		},
		{
			name:   "codeowners_ownership",
			domain: reducercontract.DomainCodeownersOwnership,
			envs: []facts.Envelope{
				repoFact("scope-1", "gen-1", "r1", "repository:missing", false, nil, nil),
				codeownersFact("scope-1", "gen-1", "co1", "repository:missing", ".github/CODEOWNERS", "*.go", 0, []string{"@org/platform"}),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := loadBundledPack(t, tc.domain)
			intent := reducercontract.Intent{
				IntentID: "i-missing-repo-" + tc.name, ScopeID: "scope-1", GenerationID: "gen-1",
				Domain: cp.Domain, AttemptCount: 1,
			}

			// 1. Missing Repository causes WriteEdgesCounted to report 0 matched edges ->
			//    Handler MUST defer with retryable NodesNotReadyError (never silent success).
			wMissing := &recordingRepoGraphWriters{}
			wMissing.unmatchedEdges = 1
			hMissing := rulepack.Handler{
				Pack: cp, Reader: &recordingReader{envs: tc.envs},
				Nodes: wMissing, Edges: wMissing, AdmissionWriter: wMissing,
			}
			_, err := hMissing.Handle(context.Background(), intent)
			var nr rulepack.NodesNotReadyError
			if !errors.As(err, &nr) {
				t.Fatalf("missing Repository err = %v, want NodesNotReadyError", err)
			}
			if !nr.Retryable() || nr.FailureClass() != readiness.RulePackNodesNotReadyFailureClass {
				t.Fatalf("NodesNotReadyError retryable=%v class=%q, want true/%q",
					nr.Retryable(), nr.FailureClass(), readiness.RulePackNodesNotReadyFailureClass)
			}

			// 2. Non-counted EdgeWriter fails closed instead of falling back to uncounted writes.
			wBare := &recordingRepoGraphWriters{}
			hBare := rulepack.Handler{
				Pack: cp, Reader: &recordingReader{envs: tc.envs},
				Nodes: wBare, Edges: bareEdgeWriter{inner: wBare}, AdmissionWriter: wBare,
			}
			if _, err := hBare.Handle(context.Background(), intent); err == nil || errors.As(err, &nr) {
				t.Fatalf("non-counted EdgeWriter err = %v, want non-readiness fail-closed error", err)
			}

			// 3. Once Repository commits and all edges match, retry succeeds.
			wReady := &recordingRepoGraphWriters{}
			hReady := rulepack.Handler{
				Pack: cp, Reader: &recordingReader{envs: tc.envs},
				Nodes: wReady, Edges: wReady, AdmissionWriter: wReady,
			}
			res, err := hReady.Handle(context.Background(), intent)
			if err != nil {
				t.Fatalf("retry after Repository commit: %v", err)
			}
			if res.Status != reducercontract.ResultStatusSucceeded || res.CanonicalWrites != 2 {
				t.Fatalf("retry result = %+v, want succeeded with 2 canonical writes", res)
			}
		})
	}
}

func TestRulePackLegacyAdoptionExternalAlwaysDisabled(t *testing.T) {
	t.Parallel()

	// Even if a caller manually constructs a CompiledPack with SourceExternal
	// and AdoptLegacyOwner/AdoptUnownedStubLabels set, Handler MUST keep
	// AdoptLegacyUnpackedOwner=false and AdoptUnownedStubOwner=false on every
	// node write, edge retract, and node retract.
	cp := loadBundledPack(t, reducercontract.DomainCodeownersOwnership)
	cp.Source = rulepack.SourceExternal
	cp.AdoptLegacyOwner = true
	cp.AdoptUnownedStubLabels = []string{"CodeownerTeam"}

	w := &recordingRepoGraphWriters{}
	h := rulepack.Handler{
		Pack: cp,
		Reader: &recordingReader{envs: []facts.Envelope{
			repoFact("scope-1", "gen-2", "r1", "repository:r1", false, nil, nil),
			codeownersFact("scope-1", "gen-2", "co1", "repository:r1", ".github/CODEOWNERS", "*.go", 0, []string{"@org/ext"}),
		}},
		Nodes: w, Edges: w, AdmissionWriter: w,
	}
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-ext-guard", ScopeID: "scope-1", GenerationID: "gen-2", Domain: cp.Domain, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(w.nodeSpecs) != 1 || w.nodeSpecs[0].AdoptLegacyUnpackedOwner || w.nodeSpecs[0].AdoptUnownedStubOwner {
		t.Fatalf("SourceExternal node write must never adopt legacy/stub owners: %+v", w.nodeSpecs)
	}
	if len(w.edgeSpecs) != 1 || !w.edgeSpecs[0].PreserveForeignOwner || w.edgeSpecs[0].AdoptLegacyUnpackedOwner {
		t.Fatalf("SourceExternal edge write must preserve foreign edges and never adopt legacy owners: %+v", w.edgeSpecs)
	}
	if len(w.repoEdgeRetracts) != 1 || w.repoEdgeRetracts[0].spec.AdoptLegacyUnpackedOwner {
		t.Fatalf("SourceExternal repo edge retract must never adopt legacy owners: %+v", w.repoEdgeRetracts)
	}
	if len(w.nodeRetracts) != 1 || w.nodeRetracts[0].AdoptLegacyUnpackedOwner {
		t.Fatalf("SourceExternal node retract must never adopt legacy owners: %+v", w.nodeRetracts)
	}
}

func TestBundledRulePackPropertyKeyedEdgeInventory(t *testing.T) {
	t.Parallel()

	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded(bundled.FS): %v", err)
	}
	got := map[string][]string{}
	for _, cp := range packs {
		for _, o := range cp.Pack.Outputs {
			if o.Kind != pack.OutputEdge {
				continue
			}
			b := cp.Edges[o.Label]
			srcKeys := b.SourceKeys
			if len(srcKeys) == 0 {
				srcKeys = []string{b.SourceKey}
			}
			tgtKeys := b.TargetKeys
			if len(tgtKeys) == 0 {
				tgtKeys = []string{b.TargetKey}
			}
			cypher, err := generic.EdgeUpsertCypher(generic.EdgeWriteSpec{
				SourceLabel:              b.SourceLabel,
				TargetLabel:              b.TargetLabel,
				SourceIdentityKeys:       srcKeys,
				TargetIdentityKeys:       tgtKeys,
				EdgeType:                 o.Label,
				RelationshipIdentityKeys: o.EdgeIdentityKeys,
			})
			if err != nil {
				t.Fatalf("EdgeUpsertCypher(%s/%s): %v", cp.Domain, o.Label, err)
			}
			if len(o.EdgeIdentityKeys) > 0 {
				if !strings.Contains(cypher, "MERGE (source)-[rel:"+o.Label+" {") {
					t.Fatalf("pack %s edge %s expected property-keyed MERGE, got:\n%s", cp.Domain, o.Label, cypher)
				}
				got[o.Label] = slices.Clone(o.EdgeIdentityKeys)
			} else if strings.Contains(cypher, "MERGE (source)-[rel:"+o.Label+" {") {
				t.Fatalf("pack %s edge %s unexpectedly emitted property-keyed MERGE:\n%s", cp.Domain, o.Label, cypher)
			}
		}
	}
	want := map[string][]string{
		// CAN_ASSUME keys on writer_key so the Tier-3 role-chain plugin's
		// host-keyed edges on the same pair stay separate relationships.
		"CAN_ASSUME":         {"writer_key"},
		"DECLARES_CODEOWNER": {"pattern", "source_path"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bundled rule-pack property-keyed edge inventory = %v, want %v", got, want)
	}
}
