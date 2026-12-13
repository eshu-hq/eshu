// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// oversizedManagementFinding builds a finding whose evidence and candidate
// lists exceed the per-finding caps, with duplicate candidates so the dedupe
// is exercised alongside the cap.
func oversizedManagementFinding(arn string) ManagementFindingRow {
	n := managementFindingEvidenceCap + 37
	m := managementFindingListCap + 23
	evidence := make([]ManagementEvidenceRow, 0, n)
	for i := 0; i < n; i++ {
		evidence = append(evidence, ManagementEvidenceRow{
			ID:           fmt.Sprintf("ev-%04d", i),
			EvidenceType: "aws_raw_tag",
			Key:          fmt.Sprintf("tag:k%04d", i),
			Value:        "v",
		})
	}
	var services, envs, paths []string
	for i := 0; i < m; i++ {
		services = append(services, fmt.Sprintf("svc-%04d", i), fmt.Sprintf("svc-%04d", i))
		envs = append(envs, fmt.Sprintf("env-%04d", i))
		paths = append(paths, fmt.Sprintf("path-%04d", i))
	}
	return ManagementFindingRow{
		ID:                    "fact:oversized",
		Provider:              "aws",
		ResourceType:          "s3",
		ResourceID:            "big-bucket",
		ARN:                   arn,
		FindingKind:           "unknown_cloud_resource",
		ManagementStatus:      "unknown_management",
		ScopeID:               "aws:123456789012:us-east-1:s3",
		RecommendedAction:     "expand_collector_coverage_or_permissions",
		ServiceCandidates:     services,
		EnvironmentCandidates: envs,
		DependencyPaths:       paths,
		Evidence:              evidence,
	}
}

func TestManagementExactRoutesCapEvidenceAndCandidateLists(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:s3:::big-bucket"
	for _, route := range []string{
		"/api/v0/iac/management-status",
		"/api/v0/iac/management-status/explain",
	} {
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			handler := &Handler{
				Profile:    querycontract.ProfileLocalAuthoritative,
				Management: fakeIaCManagementStore{rows: []ManagementFindingRow{oversizedManagementFinding(arn)}},
			}
			mux := http.NewServeMux()
			handler.Mount(mux)
			req := httptest.NewRequest(http.MethodPost, route, bytes.NewBufferString(`{"account_id":"123456789012","arn":"`+arn+`"}`))
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
			}
			var resp struct {
				Data struct {
					Finding        ManagementFindingRow      `json:"finding"`
					EvidenceGroups []managementEvidenceGroup `json:"evidence_groups"`
					Limitations    []string                  `json:"limitations"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			f := resp.Data.Finding
			if got := len(f.Evidence); got != managementFindingEvidenceCap {
				t.Fatalf("len(evidence) = %d, want %d", got, managementFindingEvidenceCap)
			}
			if f.Evidence[0].ID != "ev-0000" || f.Evidence[managementFindingEvidenceCap-1].ID != fmt.Sprintf("ev-%04d", managementFindingEvidenceCap-1) {
				t.Fatalf("evidence is not the stable leading prefix: first=%s last=%s", f.Evidence[0].ID, f.Evidence[managementFindingEvidenceCap-1].ID)
			}
			for name, got := range map[string][]string{
				"service_candidates":     f.ServiceCandidates,
				"environment_candidates": f.EnvironmentCandidates,
				"dependency_paths":       f.DependencyPaths,
			} {
				if len(got) != managementFindingListCap {
					t.Fatalf("len(%s) = %d, want %d", name, len(got), managementFindingListCap)
				}
			}
			if f.ServiceCandidates[0] != "svc-0000" || f.ServiceCandidates[1] != "svc-0001" {
				t.Fatalf("service candidates not deduped in order: %v", f.ServiceCandidates[:3])
			}
			if !slices.Contains(resp.Data.Limitations, managementFindingTruncatedLimitation) {
				t.Fatalf("limitations = %v, want %q", resp.Data.Limitations, managementFindingTruncatedLimitation)
			}
			if route == "/api/v0/iac/management-status/explain" {
				total := 0
				for _, group := range resp.Data.EvidenceGroups {
					total += len(group.Evidence)
				}
				if total != managementFindingEvidenceCap {
					t.Fatalf("evidence_groups total = %d, want %d", total, managementFindingEvidenceCap)
				}
			}
		})
	}
}

func TestManagementExactRouteBelowCapIsUnchanged(t *testing.T) {
	t.Parallel()

	finding := ManagementFindingRow{
		ServiceCandidates: []string{"a", "b"},
		Evidence:          []ManagementEvidenceRow{{ID: "1"}, {ID: "2"}},
	}
	if truncated := capManagementFindingLists(&finding); truncated {
		t.Fatalf("truncated = true below cap")
	}
	if len(finding.Evidence) != 2 || len(finding.ServiceCandidates) != 2 {
		t.Fatalf("below-cap finding mutated: %#v", finding)
	}
}
