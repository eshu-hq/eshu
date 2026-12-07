// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recordpseudo_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducerawscloud "github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/containerimage"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	"github.com/eshu-hq/eshu/go/internal/replay/record"
	"github.com/eshu-hq/eshu/go/internal/replay/recordpseudo"
)

// shape is what the reducer extractors see: the exact inputs the graph
// writers MERGE. The numbers asserted below are the design's (#6965 Phase 3,
// shim run 3); if one differs, the assertion is NOT adjusted -- the
// discrepancy is reported.
type shape struct {
	nodes        int
	nodeTypes    map[string]int
	distinctUIDs int
	relRows      map[string]int
	imageRows    map[string]int
	usesRows     int
	usesEnvs     map[string]int
	canPerform   int
	canPerformBy map[string]int
	ciDecisions  int
}

func loadAll(t *testing.T, path string) ([][]facts.Envelope, []string) {
	t.Helper()
	src, err := cassette.NewSource(path)
	if err != nil {
		t.Fatal(err)
	}
	return drainSource(t, src)
}

func drainSource(t *testing.T, src collector.Source) ([][]facts.Envelope, []string) {
	t.Helper()
	var gens [][]facts.Envelope
	var ids []string
	for {
		gen, ok, err := src.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return gens, ids
		}
		var envs []facts.Envelope
		for e := range gen.Facts {
			envs = append(envs, e)
		}
		gens = append(gens, envs)
		ids = append(ids, gen.Scope.ScopeID)
	}
}

func measure(t *testing.T, gens [][]facts.Envelope, scopeIDs []string) shape {
	t.Helper()
	sh := shape{nodeTypes: map[string]int{}, relRows: map[string]int{}, imageRows: map[string]int{}, usesEnvs: map[string]int{}, canPerformBy: map[string]int{}}
	var all, allRes, allPerm []facts.Envelope
	uids := map[string]struct{}{}
	for gi, envs := range gens {
		all = append(all, envs...)
		var res, rel []facts.Envelope
		for _, e := range envs {
			switch e.FactKind {
			case cloud.AWSResourceFactKind:
				res = append(res, e)
				allRes = append(allRes, e)
			case cloud.AWSRelationshipFactKind:
				rel = append(rel, e)
			case cloud.AWSIAMPermissionFactKind:
				allPerm = append(allPerm, e)
			}
		}
		rows, quarantined, err := reducer.ExtractCloudResourceNodeRows(res)
		if err != nil || len(quarantined) != 0 {
			t.Fatalf("ExtractCloudResourceNodeRows: err=%v quarantined=%d", err, len(quarantined))
		}
		sh.nodes += len(rows)
		for _, r := range rows {
			sh.nodeTypes[fmt.Sprint(r["resource_type"])]++
			uids[fmt.Sprint(r["uid"])] = struct{}{}
		}
		relRows, _, relQ, err := reducer.ExtractAWSRelationshipEdgeRows(res, rel, scopeIDs[gi])
		if err != nil || len(relQ) != 0 {
			t.Fatalf("ExtractAWSRelationshipEdgeRows: err=%v quarantined=%d", err, len(relQ))
		}
		for _, r := range relRows {
			sh.relRows[fmt.Sprint(r["relationship_type"])+"|"+fmt.Sprint(r["resolution_mode"])]++
		}
		imageRows, _, imageQ, err := reducerawscloud.ExtractAWSCloudImageEdgeRows(res, rel)
		if err != nil || len(imageQ) != 0 {
			t.Fatalf("ExtractAWSCloudImageEdgeRows: err=%v quarantined=%d", err, len(imageQ))
		}
		for _, r := range imageRows {
			sh.imageRows[fmt.Sprint(r["relationship_type"])+"|"+fmt.Sprint(r["resolution_mode"])]++
		}
	}
	sh.distinctUIDs = len(uids)
	usesRows, _, usesQ, err := reducer.ExtractWorkloadCloudRelationshipRows(all)
	if err != nil || len(usesQ) != 0 {
		t.Fatalf("ExtractWorkloadCloudRelationshipRows: err=%v quarantined=%d", err, len(usesQ))
	}
	sh.usesRows = len(usesRows)
	for _, r := range usesRows {
		sh.usesEnvs[fmt.Sprint(r["environment"])]++
	}
	canPerform, err := iamcan.ExtractIAMCanPerformEdges(allRes, allPerm)
	if err != nil {
		t.Fatalf("ExtractIAMCanPerformEdges: %v", err)
	}
	sh.canPerform = len(canPerform.Edges)
	sh.canPerformBy = canPerform.EdgesByMode
	sh.ciDecisions = len(containerimage.BuildContainerImageIdentityDecisions(all))
	return sh
}

func withoutAdditiveScopes(gens [][]facts.Envelope, scopeIDs []string) ([][]facts.Envelope, []string) {
	filteredGens := make([][]facts.Envelope, 0, len(gens))
	filteredIDs := make([]string, 0, len(scopeIDs))
	for i, envs := range gens {
		isAdditive := false
		for _, e := range envs {
			if e.FactKind != cloud.AWSResourceFactKind {
				continue
			}
			switch e.Payload["resource_type"] {
			case "aws_appsync_graphql_api", "aws_eks_cluster", "aws_eks_nodegroup", "aws_eks_addon":
				isAdditive = true
			}
		}
		if !isAdditive {
			filteredGens = append(filteredGens, envs)
			filteredIDs = append(filteredIDs, scopeIDs[i])
		}
	}
	return filteredGens, filteredIDs
}

func assertEKSAdditiveScope(t *testing.T, gens [][]facts.Envelope, scopeIDs []string) {
	t.Helper()
	wantPaths := map[string]string{
		"aws_eks_cluster":   ":cluster/",
		"aws_eks_nodegroup": ":nodegroup/",
		"aws_eks_addon":     ":addon/",
	}
	seen := map[string]int{}
	scopes := 0
	for i, scopeID := range scopeIDs {
		if !strings.HasSuffix(scopeID, ":eks") {
			continue
		}
		scopes++
		if len(gens[i]) != 3 {
			t.Errorf("EKS scope facts=%d, want 3", len(gens[i]))
		}
		for _, e := range gens[i] {
			resourceType, _ := e.Payload["resource_type"].(string)
			path, wanted := wantPaths[resourceType]
			resourceID, idOK := e.Payload["resource_id"].(string)
			arn, arnOK := e.Payload["arn"].(string)
			if e.FactKind != cloud.AWSResourceFactKind || !wanted || !idOK || !arnOK ||
				resourceID != arn || !strings.HasPrefix(resourceID, "arn:aws:eks:") || !strings.Contains(resourceID, path) {
				t.Errorf("EKS fact kind/type or scanner ARN shape changed")
			}
			seen[resourceType]++
		}
	}
	if scopes != 1 || fmt.Sprint(seen) != fmt.Sprint(map[string]int{"aws_eks_cluster": 1, "aws_eks_nodegroup": 1, "aws_eks_addon": 1}) {
		t.Errorf("EKS scopes=%d resource types=%v, want one scope with one cluster, nodegroup and add-on", scopes, seen)
	}
}

func scopeServiceCounts(scopeIDs []string) map[string]int {
	counts := make(map[string]int, len(scopeIDs))
	for _, id := range scopeIDs {
		counts[id[strings.LastIndex(id, ":")+1:]]++
	}
	return counts
}

func TestAWSCorpusShapePreserved(t *testing.T) {
	rawPath := filepath.Join(corpusDir, "awscloud", "supply-chain-demo.json")
	key := mustKey(t, keyA)
	pseudoPath := filepath.Join(t.TempDir(), "pseudo.json")
	recordBytes(t, pseudoPath, committedSource(t, "awscloud"), key)

	rawGens, rawIDs := loadAll(t, rawPath)
	pseudoGens, pseudoIDs := loadAll(t, pseudoPath)
	raw := measure(t, rawGens, rawIDs)
	pseudo := measure(t, pseudoGens, pseudoIDs)
	baselineRawGens, baselineRawIDs := withoutAdditiveScopes(rawGens, rawIDs)
	baselinePseudoGens, baselinePseudoIDs := withoutAdditiveScopes(pseudoGens, pseudoIDs)
	baselineRaw := measure(t, baselineRawGens, baselineRawIDs)
	baselinePseudo := measure(t, baselinePseudoGens, baselinePseudoIDs)
	wantServices := map[string]int{"ec2": 1, "ecr": 1, "ecs": 1, "iam": 2, "lambda": 1, "s3": 1, "appsync": 1, "eks": 1}
	if fmt.Sprint(scopeServiceCounts(rawIDs)) != fmt.Sprint(wantServices) || fmt.Sprint(scopeServiceCounts(pseudoIDs)) != fmt.Sprint(wantServices) {
		t.Fatalf("scope services raw=%v pseudonymized=%v; want %v", scopeServiceCounts(rawIDs), scopeServiceCounts(pseudoIDs), wantServices)
	}
	assertEKSAdditiveScope(t, rawGens, rawIDs)
	assertEKSAdditiveScope(t, pseudoGens, pseudoIDs)

	// Keep #6965's seven-scope baseline exact on BOTH sides. AppSync and EKS
	// extensions are asserted separately below so they cannot rewrite it.
	// The #9307 ECS extension re-types the ECS rows to the collector's
	// aws_ecs_* resource types and adds one aws_ecs_service and one
	// aws_ecs_task CloudResource row plus two aws_image_reference facts; #12221
	// projects one RUNS_IMAGE edge per digest-resolved container on those two
	// aws_ecs_task rows alongside the Lambda lambda_function_uses_image edge,
	// so the baseline pins below carry those three image rows on both sides.
	wantTypes := map[string]int{"aws_ec2_ami": 1, "aws_iam_role": 1, "aws_s3_bucket": 1, "ecr.repository": 1, "aws_ecs_service": 2, "aws_ecs_task": 2, "aws_ecs_task_definition": 1, "lambda.function": 3}
	wantImageRows := map[string]int{
		"RUNS_IMAGE|container_image_digest":                 2,
		"lambda_function_uses_image|container_image_digest": 1,
	}
	for label, sh := range map[string]shape{"raw baseline": baselineRaw, "pseudonymized baseline": baselinePseudo} {
		if sh.nodes != 12 || sh.distinctUIDs != 12 {
			t.Errorf("%s: CloudResource rows=%d distinct uids=%d, want 12/12", label, sh.nodes, sh.distinctUIDs)
		}
		if fmt.Sprint(sh.nodeTypes) != fmt.Sprint(wantTypes) {
			t.Errorf("%s: resource_type multiset=%v, want %v", label, sh.nodeTypes, wantTypes)
		}
		if fmt.Sprint(sh.relRows) != fmt.Sprint(map[string]int{"ec2_instance_uses_ami|bare_id": 1}) {
			t.Errorf("%s: relationship rows=%v, want ec2_instance_uses_ami|bare_id:1", label, sh.relRows)
		}
		if fmt.Sprint(sh.imageRows) != fmt.Sprint(wantImageRows) {
			t.Errorf("%s: image rows=%v, want %v", label, sh.imageRows, wantImageRows)
		}
		if sh.usesRows != 2 || fmt.Sprint(sh.usesEnvs) != fmt.Sprint(map[string]int{"prod": 1, "stage": 1}) {
			t.Errorf("%s: USES rows=%d envs=%v, want 2 (prod 1, stage 1)", label, sh.usesRows, sh.usesEnvs)
		}
		if sh.canPerform != 1 || fmt.Sprint(sh.canPerformBy) != fmt.Sprint(map[string]int{"exact_arn": 1}) {
			t.Errorf("%s: CAN_PERFORM=%d by mode %v, want 1 exact_arn", label, sh.canPerform, sh.canPerformBy)
		}
		if sh.ciDecisions != 4 {
			t.Errorf("%s: container-image identity decisions=%d, want 4", label, sh.ciDecisions)
		}
	}
	for label, sh := range map[string]shape{"raw full corpus": raw, "pseudonymized full corpus": pseudo} {
		if sh.nodes != 16 || sh.distinctUIDs != 16 || sh.nodeTypes["aws_appsync_graphql_api"] != 1 ||
			sh.nodeTypes["aws_eks_cluster"] != 1 || sh.nodeTypes["aws_eks_nodegroup"] != 1 || sh.nodeTypes["aws_eks_addon"] != 1 {
			t.Errorf("%s: CloudResource rows=%d distinct uids=%d additive types=%v; want 16/16 and one AppSync, cluster, nodegroup and add-on", label, sh.nodes, sh.distinctUIDs, sh.nodeTypes)
		}
		if len(rawGens) != 9 || len(pseudoGens) != 9 {
			t.Errorf("full corpus scopes raw=%d pseudonymized=%d; want 9/9", len(rawGens), len(pseudoGens))
		}
		if fmt.Sprint(sh.relRows) != fmt.Sprint(baselineRaw.relRows) || fmt.Sprint(sh.imageRows) != fmt.Sprint(baselineRaw.imageRows) || sh.usesRows != baselineRaw.usesRows || sh.canPerform != baselineRaw.canPerform {
			t.Errorf("%s changed existing relationship or identity counts: rel=%v image=%v uses=%d IAM=%d", label, sh.relRows, sh.imageRows, sh.usesRows, sh.canPerform)
		}
	}

	// Fact-level bijection retains the baseline assertion and also covers the
	// AppSync and EKS extensions in the full corpus.
	wrapped, _, err := recordpseudo.Wrap(committedSource(t, "awscloud"), key, record.Policy())
	if err != nil {
		t.Fatal(err)
	}
	mappedGens, mappedIDs := drainSource(t, wrapped)
	byScope := map[string]map[string]facts.Envelope{}
	pseudoKeys := map[string]int{}
	for gi := range pseudoGens {
		m := map[string]facts.Envelope{}
		for _, e := range pseudoGens[gi] {
			m[e.StableFactKey] = e
			pseudoKeys[e.StableFactKey]++
		}
		byScope[pseudoIDs[gi]] = m
	}
	paired, total, rawKeys := 0, 0, map[string]int{}
	for gi := range rawGens {
		if len(mappedGens[gi]) != len(rawGens[gi]) {
			t.Fatalf("scope %d: %d raw facts, %d mapped", gi, len(rawGens[gi]), len(mappedGens[gi]))
		}
		m, ok := byScope[mappedIDs[gi]]
		if !ok {
			t.Fatalf("raw scope %d has no recorded counterpart", gi)
		}
		for fi, e := range rawGens[gi] {
			total++
			rawKeys[e.StableFactKey]++
			pe, ok := m[mappedGens[gi][fi].StableFactKey]
			if !ok {
				t.Fatalf("raw fact %d/%d has no recorded counterpart", gi, fi)
			}
			if pe.FactKind != e.FactKind {
				t.Fatalf("fact kind drift on %d/%d", gi, fi)
			}
			paired++
		}
	}
	if total != 30 || paired != 30 || len(rawKeys) != 30 || len(pseudoKeys) != 30 || len(rawGens) != 9 || len(pseudoGens) != 9 {
		t.Errorf("full facts=%d paired=%d rawKeys=%d pseudoKeys=%d scopes raw=%d pseudo=%d; want 30/30/30/30/9/9", total, paired, len(rawKeys), len(pseudoKeys), len(rawGens), len(pseudoGens))
	}
	baselineFacts := 0
	for _, gen := range baselineRawGens {
		baselineFacts += len(gen)
	}
	if baselineFacts != 26 || len(baselineRawGens) != 7 || len(baselinePseudoGens) != 7 {
		t.Errorf("baseline facts=%d scopes raw=%d pseudonymized=%d; want 26/7/7", baselineFacts, len(baselineRawGens), len(baselinePseudoGens))
	}
}

// TestAWSCorpusSiblingsJoin: the ociregistry and terraformstate cassettes
// rewritten with the SAME dictionary still carry the two join literals the
// reducers match against the awscloud recording -- the lambda image's
// oci-descriptor uid and the ec2 instance ARN.
func TestAWSCorpusSiblingsJoin(t *testing.T) {
	key := mustKey(t, keyA)
	pseudoPath := filepath.Join(t.TempDir(), "pseudo.json")
	recordBytes(t, pseudoPath, committedSource(t, "awscloud"), key)
	pseudoGens, _ := loadAll(t, pseudoPath)
	var resolvedImage, ec2ARN string
	for _, envs := range pseudoGens {
		for _, e := range envs {
			if attrs, ok := e.Payload["attributes"].(map[string]any); ok {
				if v, ok := attrs["resolved_image_uri"].(string); ok {
					resolvedImage = v
				}
			}
			if e.FactKind == cloud.AWSResourceFactKind && e.Payload["resource_type"] == "aws_ec2_instance" {
				ec2ARN, _ = e.Payload["arn"].(string)
			}
		}
	}
	if resolvedImage == "" || ec2ARN == "" {
		t.Fatal("pseudonymized corpus lost the lambda image uri or the ec2 instance ARN")
	}
	before, digest, _ := strings.Cut(resolvedImage, "@")
	wantDescriptor := "oci-descriptor://" + strings.ToLower(before) + "@" + digest

	// Same-dictionary substitution of the sibling cassettes: wrap them under
	// the same key with a policy that classifies their identity fields.
	siblingPolicy := recordpseudo.Policy{Fields: map[string]recordpseudo.Class{
		"registry": recordpseudo.ClassHost, "repository": recordpseudo.ClassIdent, "descriptor_id": recordpseudo.ClassIdent,
		"image_ref": recordpseudo.ClassECRRef, "reference": recordpseudo.ClassECRRef, "arn": recordpseudo.ClassARN,
		"image_uri": recordpseudo.ClassECRRef, "id": recordpseudo.ClassIdent, "resource_id": recordpseudo.ClassIdent,
	}}
	for _, sibling := range []string{"ociregistry", "terraformstate"} {
		raw, err := os.ReadFile(filepath.Join(corpusDir, sibling, "supply-chain-demo.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "123456789012") {
			t.Fatalf("%s no longer carries the documentation account; the join fixture changed", sibling)
		}
		rewritten := sameDictionary(t, key, siblingPolicy, string(raw))
		switch sibling {
		case "ociregistry":
			if !strings.Contains(rewritten, wantDescriptor) {
				t.Errorf("lambda->ContainerImage join uid is absent from the rewritten ociregistry cassette")
			}
		case "terraformstate":
			if !strings.Contains(rewritten, ec2ARN) {
				t.Errorf("ec2 instance ARN is absent from the rewritten terraformstate cassette")
			}
		}
	}
}

// sameDictionary substitutes the awscloud dictionary into text: it wraps the
// awscloud cassette to learn under key, then wraps a sibling document whose
// only string is text so the same tokens are rewritten.
func sameDictionary(t *testing.T, key recordpseudo.Key, policy recordpseudo.Policy, text string) string {
	t.Helper()
	joined := recordpseudo.Policy{Fields: map[string]recordpseudo.Class{"document": recordpseudo.ClassKeep}}
	for k, v := range record.Policy().Fields {
		joined.Fields[k] = v
	}
	for k, v := range policy.Fields {
		joined.Fields[k] = v
	}
	// Learn from the awscloud corpus, then substitute in the sibling text via
	// a Keep field: Keep values are substituted but never learned.
	awsGens, _ := loadAll(t, filepath.Join(corpusDir, "awscloud", "supply-chain-demo.json"))
	var gens []collector.CollectedGeneration
	for _, envs := range awsGens {
		payloads := make([]map[string]any, 0, len(envs))
		for _, e := range envs {
			payloads = append(payloads, e.Payload)
		}
		gens = append(gens, generation("aws:corpus", nil, payloads...))
	}
	gens = append(gens, generation("sibling", nil, map[string]any{"document": text}))
	payloads, _ := wrapAll(t, &sliceSource{gens: gens}, key, joined)
	out, _ := payloads[len(payloads)-1]["document"].(string)
	return out
}
