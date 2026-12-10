// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type ownershipStubGraph struct {
	handler func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (s *ownershipStubGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if s.handler == nil {
		return nil, nil
	}
	return s.handler(cypher, params)
}

func (s *ownershipStubGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := s.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func TestCodeAndIaCSectionOwnershipAndPipelinesHydration(t *testing.T) {
	t.Parallel()

	g := &ownershipStubGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (tsr:TerraformStateResource)-[:APPLIED_AS]->(h:CloudResource"):
				return []map[string]any{
					{
						"tsr_uid":       "tsr:1",
						"address":       "module.web.aws_instance.app",
						"resource_type": "aws_instance",
						"tsr_scope_id":  "aws:111111111111:us-east-1",
					},
				}, nil
			case strings.Contains(cypher, "<-[:MATCHES_STATE]-(tr:TerraformResource)"):
				return []map[string]any{
					{
						"tsr_uid":          "tsr:1",
						"repo_id":          "repo-1",
						"repo_name":        "acme/infra-app",
						"file_path":        "terraform/ec2.tf",
						"tf_address":       "aws_instance.app",
						"tf_resource_type": "aws_instance",
						"line_number":      int64(42),
					},
				}, nil
			case strings.Contains(cypher, "DECLARES_CODEOWNER"):
				return []map[string]any{
					{"repo_id": "repo-1", "owner_ref": "@acme/platform-sec", "order_index": int64(5)},
					{"repo_id": "repo-1", "owner_ref": "@acme/default", "order_index": int64(1)},
				}, nil
			case strings.Contains(cypher, "MATCH (repo:Repository {id: target_repo_id})"):
				return []map[string]any{
					{
						"repo_id":    "repo-1",
						"repo_slug":  "acme/infra-app",
						"remote_url": "https://github.com/acme/infra-app.git",
					},
				}, nil
			case strings.Contains(cypher, "HAS_DEPLOYMENT_EVIDENCE"):
				return []map[string]any{
					{
						"repo_id":       "repo-1",
						"pipeline_kind": "argocd",
						"name":          "app-prod",
						"path":          "deploy/argocd/app.yaml",
						"source_repo":   "acme/infra-app",
					},
				}, nil
			case strings.Contains(cypher, "MATCH (f:File {repo_id: target_repo_id})"):
				return []map[string]any{
					{
						"repo_id":       "repo-1",
						"pipeline_kind": "github_actions",
						"name":          "deploy.yml",
						"path":          ".github/workflows/deploy.yml",
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	cand := &hostCandidate{
		Identity:     HostIdentity{UID: "host:1", ResourceID: "i-111111111111"},
		OwningRepoID: "repo-1",
	}
	deps := Dependencies{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	access := querycontract.RepositoryAccessFilterFromContext(context.Background())

	sec, _, _, err := readCodeAndIaCSection(context.Background(), deps, cand, 25, access, ownership.Checker{Graph: g}, nil)
	if err != nil {
		t.Fatalf("readCodeAndIaCSection: %v", err)
	}
	if sec.Status != statusObserved {
		t.Fatalf("status = %q, want observed", sec.Status)
	}
	if sec.OwningRepo == nil || sec.OwningRepo.RepoID != "repo-1" || sec.OwningRepo.RepoSlug != "acme/infra-app" || sec.OwningRepo.RemoteURL != "https://github.com/acme/infra-app.git" {
		t.Fatalf("owning_repo = %+v", sec.OwningRepo)
	}
	if sec.EffectiveOwner != "@acme/platform-sec" {
		t.Fatalf("effective_owner = %q, want @acme/platform-sec", sec.EffectiveOwner)
	}
	if len(sec.TerraformHCLHandles) != 1 || sec.TerraformHCLHandles[0].FilePath != "terraform/ec2.tf" || sec.TerraformHCLHandles[0].Address != "aws_instance.app" {
		t.Fatalf("terraform_hcl_handles = %+v", sec.TerraformHCLHandles)
	}
	if len(sec.DeploymentPipelines) != 2 {
		t.Fatalf("deployment_pipelines = %+v, want 2", sec.DeploymentPipelines)
	}

	// Scoped caller without repo-1 grant must not see owning_repo or pipelines.
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-other"},
	})
	scopedAccess := querycontract.RepositoryAccessFilterFromContext(scopedCtx)
	secScoped, _, _, err := readCodeAndIaCSection(scopedCtx, deps, cand, 25, scopedAccess, ownership.Checker{Graph: g}, []string{"repo-other"})
	if err != nil {
		t.Fatalf("scoped readCodeAndIaCSection: %v", err)
	}
	if secScoped.OwningRepo != nil || secScoped.EffectiveOwner != "" || len(secScoped.DeploymentPipelines) != 0 {
		t.Fatalf("scoped caller leaked ungranted ownership: %+v", secScoped)
	}
}

func TestReadForensicLogSectionDeduplicatesRepeatedSinks(t *testing.T) {
	t.Parallel()

	g := &ownershipStubGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "AWS_ec2_network_interface_attached_to_resource"):
				return []map[string]any{{"eni_uid": "eni:1"}, {"eni_uid": "eni:2"}}, nil
			case strings.Contains(cypher, "AWS_ec2_network_interface_uses_security_group"):
				return []map[string]any{{"node_uid": "vpc:1"}}, nil
			case strings.Contains(cypher, "MATCH (src:CloudResource {uid: src_uid})-[l:LOGS_TO]->(sink:CloudResource)"):
				return []map[string]any{
					{
						"source_uid":          "eni:1",
						"log_source_type":     "vpc_flow_logs",
						"log_source_types":    []string{"vpc_flow_logs"},
						"target_service_type": "cloudwatch_logs",
						"target_uid":          "cw:log-group-1",
						"target_arn":          "arn:aws:logs:us-east-1:111111111111:log-group:/vpc/flow",
						"target_name":         "/vpc/flow",
						"resolution_mode":     "exact",
					},
					{
						"source_uid":          "eni:2",
						"log_source_type":     "vpc_flow_logs",
						"log_source_types":    []string{"vpc_flow_logs", "eni_flow"},
						"target_service_type": "cloudwatch_logs",
						"target_uid":          "cw:log-group-1",
						"target_arn":          "arn:aws:logs:us-east-1:111111111111:log-group:/vpc/flow",
						"target_name":         "/vpc/flow",
						"resolution_mode":     "exact",
					},
					{
						"source_uid":          "host:1",
						"log_source_type":     "cloudtrail",
						"log_source_types":    []string{"cloudtrail"},
						"target_service_type": "s3",
						"target_uid":          "s3:audit-bucket",
						"target_arn":          "arn:aws:s3:::acme-audit-logs",
						"target_name":         "acme-audit-logs",
						"resolution_mode":     "exact",
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	deps := Dependencies{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	sec, _, err := readForensicLogSection(context.Background(), deps, "host:1", nil, 25)
	if err != nil {
		t.Fatalf("readForensicLogSection: %v", err)
	}
	if sec.Status != statusObserved || len(sec.Sinks) != 2 {
		t.Fatalf("sinks = %+v, want 2 deduplicated sinks", sec.Sinks)
	}
	if len(sec.Sinks[0].LogSourceTypes) != 2 {
		t.Fatalf("merged log_source_types = %+v, want 2 merged types", sec.Sinks[0].LogSourceTypes)
	}
}
