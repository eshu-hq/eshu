// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package ownership

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// TestOwnershipResolveLiveEC2ParentInheritanceAndProfile proves scaled live
// Neo4j behavior for EC2 display_name projection and LaunchTemplate/ASG
// inherited derived ownership (#12878) across a 100-instance batch:
//   - 40 instances: AWS_ec2_instance_uses_launch_template -> LT (MATCHES_STATE)
//   - 25 instances: AWS_autoscaling_group_contains_instance <- ASG (TRACKS_STATE)
//   - 20 instances: ASG -> AWS_autoscaling_group_uses_launch_template -> LT (owning_repo_id)
//   - 5 instances: direct exact owning_repo_id + parent LT (exact must beat derived)
//   - 5 instances: conflicting ASG vs LT MATCHES_STATE owners (fail-closed ambiguous)
//   - 5 instances: unowned LT (unresolved unscoped, not_found + nil resource scoped)
func TestOwnershipResolveLiveEC2ParentInheritanceAndProfile(t *testing.T) {
	g := openLiveOwnershipGraph(t)
	runPrefix := fmt.Sprintf("live12878-%d", time.Now().UnixNano())
	repoPrefix := "repository:" + runPrefix + "-"
	teamPrefix := "@acme/" + runPrefix + "-"
	uidPrefix := "uid:" + runPrefix + ":"

	cleanup := func() {
		for _, q := range []struct{ c, p string }{
			{`MATCH (n:CloudResource) WHERE n.uid STARTS WITH $p DETACH DELETE n`, uidPrefix},
			{`MATCH (n:TerraformStateResource) WHERE n.uid STARTS WITH $p DETACH DELETE n`, uidPrefix},
			{`MATCH (n:TerraformResource) WHERE n.repo_id STARTS WITH $p DETACH DELETE n`, repoPrefix},
			{`MATCH (n:TerraformBackend) WHERE n.uid STARTS WITH $p DETACH DELETE n`, uidPrefix},
			{`MATCH (r:Repository) WHERE r.id STARTS WITH $p DETACH DELETE r`, repoPrefix},
			{`MATCH (t:CodeownerTeam) WHERE t.ref STARTS WITH $p DETACH DELETE t`, teamPrefix},
		} {
			g.write(t, q.c, map[string]any{"p": q.p})
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const (
		totalRepos = 40
		p95Budget  = 1000 * time.Millisecond
	)

	teamRows := make([]map[string]any, 0, 10)
	for i := 0; i < 10; i++ {
		teamRows = append(teamRows, map[string]any{"ref": fmt.Sprintf("%steam-%02d", teamPrefix, i)})
	}
	g.write(t, `UNWIND $rows AS row MERGE (:CodeownerTeam {ref: row.ref})`, map[string]any{"rows": teamRows})

	repoRows := make([]map[string]any, 0, totalRepos)
	for i := 0; i < totalRepos; i++ {
		id := fmt.Sprintf("%s%04d", repoPrefix, i)
		name := fmt.Sprintf("%s-infra-%04d", runPrefix, i)
		slug := fmt.Sprintf("acme/%s", name)
		repoRows = append(repoRows, map[string]any{
			"id": id, "name": name, "path": "/repos/" + slug,
			"repo_slug": slug, "remote_url": "https://github.com/" + slug + ".git",
			"team": fmt.Sprintf("%steam-%02d", teamPrefix, i%10),
		})
	}
	g.write(t, `UNWIND $rows AS row
MERGE (r:Repository {id: row.id})
SET r.name = row.name, r.path = row.path, r.repo_slug = row.repo_slug, r.remote_url = row.remote_url
WITH r, row
MATCH (t:CodeownerTeam {ref: row.team})
CREATE (r)-[:DECLARES_CODEOWNER {pattern: '*', source_path: '.github/CODEOWNERS', order_index: 0}]->(t)`, map[string]any{"rows": repoRows})

	selectors := make([]string, 0, MaxResources)
	ec2UIDs := make([]string, 0, MaxResources)

	// 0..39: EC2 -> AWS_ec2_instance_uses_launch_template -> LT <- APPLIED_AS <- TSR <- MATCHES_STATE <- TR
	ltDirectRows := make([]map[string]any, 0, 40)
	for i := 0; i < 40; i++ {
		instID := fmt.Sprintf("i-%s-lt-%02d", runPrefix, i)
		uid := uidPrefix + "ec2-lt-" + fmt.Sprintf("%02d", i)
		arn := fmt.Sprintf("arn:aws:ec2:us-east-1:123456789012:instance/%s", instID)
		ltDirectRows = append(ltDirectRows, map[string]any{
			"uid": uid, "arn": arn, "inst_id": instID, "display_name": fmt.Sprintf("asg-lt-web-%02d", i),
			"lt_uid":  uidPrefix + "lt-direct-" + fmt.Sprintf("%02d", i),
			"tsr_uid": uidPrefix + "tsr-lt-" + fmt.Sprintf("%02d", i),
			"repo_id": fmt.Sprintf("%s%04d", repoPrefix, i%20),
		})
		selectors = append(selectors, arn)
		ec2UIDs = append(ec2UIDs, uid)
	}
	g.write(t, `UNWIND $rows AS row
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.inst_id, name: row.inst_id, display_name: row.display_name, resource_type: 'aws_ec2_instance'})
CREATE (lt:CloudResource {uid: row.lt_uid, resource_type: 'aws_ec2_launch_template', name: row.lt_uid})
CREATE (tsr:TerraformStateResource {uid: row.tsr_uid})
CREATE (tr:TerraformResource {name: row.lt_uid, repo_id: row.repo_id})
CREATE (c)-[:AWS_ec2_instance_uses_launch_template]->(lt)
CREATE (tsr)-[:APPLIED_AS]->(lt)
CREATE (tr)-[:MATCHES_STATE]->(tsr)`, map[string]any{"rows": ltDirectRows})

	// 40..64: EC2 <- AWS_autoscaling_group_contains_instance <- ASG <- APPLIED_AS <- TSR <- TRACKS_STATE <- TB
	asgBackendRows := make([]map[string]any, 0, 25)
	for i := 0; i < 25; i++ {
		instID := fmt.Sprintf("i-%s-asg-%02d", runPrefix, i)
		uid := uidPrefix + "ec2-asg-" + fmt.Sprintf("%02d", i)
		arn := fmt.Sprintf("arn:aws:ec2:us-east-1:123456789012:instance/%s", instID)
		asgBackendRows = append(asgBackendRows, map[string]any{
			"uid": uid, "arn": arn, "inst_id": instID, "display_name": fmt.Sprintf("asg-svc-%02d", i),
			"asg_uid": uidPrefix + "asg-direct-" + fmt.Sprintf("%02d", i),
			"tsr_uid": uidPrefix + "tsr-asg-" + fmt.Sprintf("%02d", i),
			"tb_uid":  uidPrefix + "tb-asg-" + fmt.Sprintf("%02d", i),
			"repo_id": fmt.Sprintf("%s%04d", repoPrefix, 10+i%10),
		})
		selectors = append(selectors, arn)
		ec2UIDs = append(ec2UIDs, uid)
	}
	g.write(t, `UNWIND $rows AS row
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.inst_id, name: row.inst_id, display_name: row.display_name, resource_type: 'aws_ec2_instance'})
CREATE (asg:CloudResource {uid: row.asg_uid, resource_type: 'aws_autoscaling_group', name: row.asg_uid})
CREATE (tsr:TerraformStateResource {uid: row.tsr_uid})
CREATE (tb:TerraformBackend {uid: row.tb_uid, repo_id: row.repo_id})
CREATE (asg)-[:AWS_autoscaling_group_contains_instance]->(c)
CREATE (tsr)-[:APPLIED_AS]->(asg)
CREATE (tb)-[:TRACKS_STATE]->(tsr)`, map[string]any{"rows": asgBackendRows})

	// 65..84: EC2 <- ASG -> LT (owning_repo_id) 2-hop inheritance
	twoHopRows := make([]map[string]any, 0, 20)
	for i := 0; i < 20; i++ {
		instID := fmt.Sprintf("i-%s-2hop-%02d", runPrefix, i)
		uid := uidPrefix + "ec2-2hop-" + fmt.Sprintf("%02d", i)
		arn := fmt.Sprintf("arn:aws:ec2:us-east-1:123456789012:instance/%s", instID)
		twoHopRows = append(twoHopRows, map[string]any{
			"uid": uid, "arn": arn, "inst_id": instID, "display_name": fmt.Sprintf("asg-2hop-%02d", i),
			"asg_uid": uidPrefix + "asg-2hop-" + fmt.Sprintf("%02d", i),
			"lt_uid":  uidPrefix + "lt-2hop-" + fmt.Sprintf("%02d", i),
			"repo_id": fmt.Sprintf("%s%04d", repoPrefix, 20+i%10),
		})
		selectors = append(selectors, arn)
		ec2UIDs = append(ec2UIDs, uid)
	}
	g.write(t, `UNWIND $rows AS row
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.inst_id, name: row.inst_id, display_name: row.display_name, resource_type: 'aws_ec2_instance'})
CREATE (asg:CloudResource {uid: row.asg_uid, resource_type: 'aws_autoscaling_group', name: row.asg_uid})
CREATE (lt:CloudResource {uid: row.lt_uid, resource_type: 'aws_ec2_launch_template', name: row.lt_uid, owning_repo_id: row.repo_id})
CREATE (asg)-[:AWS_autoscaling_group_contains_instance]->(c)
CREATE (asg)-[:AWS_autoscaling_group_uses_launch_template]->(lt)`, map[string]any{"rows": twoHopRows})

	// 85..89: Direct exact owning_repo_id + parent LT (exact must beat parent derived)
	exactWinsRows := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		instID := fmt.Sprintf("i-%s-exact-%02d", runPrefix, i)
		uid := uidPrefix + "ec2-exact-" + fmt.Sprintf("%02d", i)
		arn := fmt.Sprintf("arn:aws:ec2:us-east-1:123456789012:instance/%s", instID)
		exactWinsRows = append(exactWinsRows, map[string]any{
			"uid": uid, "arn": arn, "inst_id": instID, "display_name": fmt.Sprintf("direct-ec2-%02d", i),
			"lt_uid":      uidPrefix + "lt-exact-" + fmt.Sprintf("%02d", i),
			"direct_repo": fmt.Sprintf("%s%04d", repoPrefix, i),
			"parent_repo": fmt.Sprintf("%s%04d", repoPrefix, 30+i),
		})
		selectors = append(selectors, arn)
		ec2UIDs = append(ec2UIDs, uid)
	}
	g.write(t, `UNWIND $rows AS row
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.inst_id, name: row.inst_id, display_name: row.display_name, resource_type: 'aws_ec2_instance', owning_repo_id: row.direct_repo})
CREATE (lt:CloudResource {uid: row.lt_uid, resource_type: 'aws_ec2_launch_template', name: row.lt_uid, owning_repo_id: row.parent_repo})
CREATE (c)-[:AWS_ec2_instance_uses_launch_template]->(lt)`, map[string]any{"rows": exactWinsRows})

	// 90..94: Conflicting ASG vs LT MATCHES_STATE owners (fail-closed ambiguous)
	ambigRows := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		instID := fmt.Sprintf("i-%s-ambig-%02d", runPrefix, i)
		uid := uidPrefix + "ec2-ambig-" + fmt.Sprintf("%02d", i)
		arn := fmt.Sprintf("arn:aws:ec2:us-east-1:123456789012:instance/%s", instID)
		ambigRows = append(ambigRows, map[string]any{
			"uid": uid, "arn": arn, "inst_id": instID, "display_name": fmt.Sprintf("ambig-ec2-%02d", i),
			"lt_uid": uidPrefix + "lt-ambig-" + fmt.Sprintf("%02d", i), "asg_uid": uidPrefix + "asg-ambig-" + fmt.Sprintf("%02d", i),
			"tsr_a": uidPrefix + "tsr-ambig-a-" + fmt.Sprintf("%02d", i), "tsr_b": uidPrefix + "tsr-ambig-b-" + fmt.Sprintf("%02d", i),
			"repo_a": fmt.Sprintf("%s%04d", repoPrefix, i), "repo_b": fmt.Sprintf("%s%04d", repoPrefix, 35+i),
		})
		selectors = append(selectors, arn)
		ec2UIDs = append(ec2UIDs, uid)
	}
	g.write(t, `UNWIND $rows AS row
CREATE (c:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.inst_id, name: row.inst_id, display_name: row.display_name, resource_type: 'aws_ec2_instance'})
CREATE (lt:CloudResource {uid: row.lt_uid, resource_type: 'aws_ec2_launch_template', name: row.lt_uid})
CREATE (asg:CloudResource {uid: row.asg_uid, resource_type: 'aws_autoscaling_group', name: row.asg_uid})
CREATE (tsrA:TerraformStateResource {uid: row.tsr_a})
CREATE (tsrB:TerraformStateResource {uid: row.tsr_b})
CREATE (trA:TerraformResource {name: row.lt_uid, repo_id: row.repo_a})
CREATE (trB:TerraformResource {name: row.asg_uid, repo_id: row.repo_b})
CREATE (c)-[:AWS_ec2_instance_uses_launch_template]->(lt)
CREATE (asg)-[:AWS_autoscaling_group_contains_instance]->(c)
CREATE (tsrA)-[:APPLIED_AS]->(lt)
CREATE (trA)-[:MATCHES_STATE]->(tsrA)
CREATE (tsrB)-[:APPLIED_AS]->(asg)
CREATE (trB)-[:MATCHES_STATE]->(tsrB)`, map[string]any{"rows": ambigRows})

	// 95..99: Unowned EC2 instances
	unownedRows := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		instID := fmt.Sprintf("i-%s-unowned-%02d", runPrefix, i)
		uid := uidPrefix + "ec2-unowned-" + fmt.Sprintf("%02d", i)
		arn := fmt.Sprintf("arn:aws:ec2:us-east-1:123456789012:instance/%s", instID)
		unownedRows = append(unownedRows, map[string]any{
			"uid": uid, "arn": arn, "inst_id": instID, "display_name": fmt.Sprintf("unowned-ec2-%02d", i),
		})
		selectors = append(selectors, arn)
		ec2UIDs = append(ec2UIDs, uid)
	}
	g.write(t, `UNWIND $rows AS row
CREATE (:CloudResource {uid: row.uid, arn: row.arn, resource_id: row.inst_id, name: row.inst_id, display_name: row.display_name, resource_type: 'aws_ec2_instance'})`, map[string]any{"rows": unownedRows})

	assertNoScan := func(leg string, ops []string) {
		for _, op := range ops {
			if strings.Contains(op, "NodeIndexScan") || strings.Contains(op, "NodeByLabelScan") || strings.Contains(op, "AllNodesScan") {
				t.Fatalf("%s planned unindexed scan operator %q (ops=%v)", leg, op, ops)
			}
		}
	}

	l2Cypher, l2Params := CloudResourceProvenanceCypher(ec2UIDs, nil, provenanceRowLimit)
	l2Hits, l2Ops, l2Rows := g.profile(t, l2Cypher, l2Params)
	assertNoScan("EC2 Leg 2", l2Ops)
	t.Logf("PROFILE ec2_leg2_provenance ec2_uids=%d rows=%d db_hits=%d", len(ec2UIDs), l2Rows, l2Hits)

	mux := http.NewServeMux()
	(&Handler{Neo4j: g}).Mount(mux)
	runHTTP := func(reqSelectors []string, ctx context.Context) ResolveResponse {
		raw, _ := json.Marshal(ResolveRequest{Resources: reqSelectors})
		req := httptest.NewRequest(http.MethodPost, "/api/v0/ownership/resolve", bytes.NewReader(raw))
		if ctx != nil {
			req = req.WithContext(ctx)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var resp ResolveResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp
	}

	resp := runHTTP(selectors, nil)
	if resp.Count != MaxResources || resp.ResolvedCount != 90 || resp.AmbiguousCount != 5 || resp.UnresolvedCount != 5 {
		t.Fatalf("EC2 100-batch counts = %+v, want 100/90/5/5", resp)
	}
	if resp.Results[0].MatchBasis != MatchBasisEC2LaunchTemplateOwner || resp.Results[0].Confidence != ConfidenceDerived ||
		resp.Results[0].Resource == nil || resp.Results[0].Resource.Name != "asg-lt-web-00" || !slices.Equal(resp.Results[0].DefaultCodeowners, []string{teamPrefix + "team-00"}) {
		t.Fatalf("direct LT result[0] = %+v", resp.Results[0])
	}
	if resp.Results[40].MatchBasis != MatchBasisEC2AutoScalingGroupOwner || resp.Results[40].Confidence != ConfidenceDerived ||
		resp.Results[40].Resource == nil || resp.Results[40].Resource.Name != "asg-svc-00" {
		t.Fatalf("direct ASG result[40] = %+v", resp.Results[40])
	}
	if resp.Results[65].MatchBasis != MatchBasisEC2LaunchTemplateOwner || resp.Results[65].Confidence != ConfidenceDerived ||
		resp.Results[65].Resource == nil || resp.Results[65].Resource.Name != "asg-2hop-00" {
		t.Fatalf("2-hop ASG->LT result[65] = %+v", resp.Results[65])
	}
	if resp.Results[85].MatchBasis != MatchBasisOwningRepoID || resp.Results[85].Confidence != ConfidenceExact {
		t.Fatalf("exact-beats-parent result[85] = %+v", resp.Results[85])
	}
	if resp.Results[90].Status != StatusAmbiguous || resp.Results[90].Reason != ReasonAmbiguousRepositoryOwnership {
		t.Fatalf("conflict result[90] = %+v", resp.Results[90])
	}

	p50, p95 := measureLiveLatencies(t, 2, 10, func() { _ = runHTTP(selectors, nil) })
	if p95 > p95Budget {
		t.Fatalf("EC2 100-batch p95=%s exceeded budget %s", p95, p95Budget)
	}
	t.Logf("SCALED_PERF ec2_100_batch p50=%s p95=%s budget=%s leg2_db_hits=%d leg2_rows=%d", p50, p95, p95Budget, l2Hits, l2Rows)

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "t-ec2", WorkspaceID: "t-ec2",
		SubjectClass: "team", SubjectIDHash: "sha256:ec2", PolicyRevisionHash: "sha256:pol",
		AllowedRepositoryIDs: []string{fmt.Sprintf("%s%04d", repoPrefix, 0)},
	})
	scopedResp := runHTTP([]string{selectors[1], selectors[95]}, scopedCtx)
	for i, item := range scopedResp.Results {
		if item.Status != StatusUnresolved || item.Reason != ReasonNotFound || item.Resource != nil {
			t.Fatalf("scoped EC2[%d] leaked metadata: %+v", i, item)
		}
	}
}
