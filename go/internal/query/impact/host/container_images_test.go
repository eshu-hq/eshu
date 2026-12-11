// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

func TestHostBlastRadiusSurfacesRunningContainerImagesAndCVEs(t *testing.T) {
	t.Parallel()

	hostUID := "aws:123456789012:us-east-1:aws_ec2_instance:i-ecs-host1"
	taskUID := "aws:123456789012:us-east-1:aws_ecs_task:task-1"
	imgUID := "oci:123456789012.dkr.ecr.us-east-1.amazonaws.com/payments@sha256:aaaa"
	digest := "sha256:" + strings.Repeat("a", 64)

	graph := &stubHostGraph{
		fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{
					"uid": hostUID, "resource_id": "i-ecs-host1",
					"resource_type": "aws_ec2_instance", "account_id": "123456789012", "region": "us-east-1",
					"scope_id": "aws:123456789012:us-east-1:ec2",
				}}, nil
			case strings.Contains(cypher, "[:RUNS_ON]") && strings.Contains(cypher, "[:RUNS_IMAGE]"):
				return []map[string]any{{
					"task_uid":     taskUID,
					"task_arn":     "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
					"task_id":      "task-1",
					"task_name":    "payments-worker",
					"image_uid":    imgUID,
					"image_digest": digest,
					"image_ref":    "v2.4.1",
					"repository":   "123456789012.dkr.ecr.us-east-1.amazonaws.com/payments",
				}}, nil
			case strings.Contains(cypher, "MATCH (img:ContainerImage {uid: img_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)") && !strings.Contains(cypher, "AND NOT"):
				return []map[string]any{
					{
						"image_uid":      imgUID,
						"cve_count":      int64(2),
						"critical_count": int64(1),
						"high_count":     int64(1),
						"cves": []any{
							map[string]any{
								"uid":               "cloud_security_finding:cve-crit",
								"cve_id":            "CVE-2026-99999",
								"source_service":    "inspector2",
								"finding_id":        "insp-crit",
								"finding_type":      "PACKAGE_VULNERABILITY",
								"severity_label":    "CRITICAL",
								"severity_rank":     int64(5),
								"title":             "OpenSSL RCE",
								"package_name":      "openssl",
								"installed_version": "3.0.1",
								"fixed_version":     "3.0.2",
								"fix_available":     true,
								"exploit_available": true,
								"epss_score":        float64(0.94),
								"last_seen_at":      "2026-12-10T10:00:00Z",
								"scope_id":          "aws:123456789012:us-east-1:inspector2",
								"scope_ids":         []any{"aws:123456789012:us-east-1:inspector2"},
							},
							map[string]any{
								"uid":            "cloud_security_finding:cve-high",
								"cve_id":         "CVE-2026-88888",
								"source_service": "inspector2",
								"finding_id":     "insp-high",
								"severity_label": "HIGH",
								"severity_rank":  int64(4),
								"scope_id":       "aws:123456789012:us-east-1:inspector2",
								"scope_ids":      []any{"aws:123456789012:us-east-1:inspector2"},
							},
						},
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	code, resp, _ := invokeServe(t, graph, `{"uid":"`+hostUID+`"}`, context.Background())
	if code != http.StatusOK || !resp.Found {
		t.Fatalf("code=%d found=%v, want 200/true", code, resp.Found)
	}
	if resp.HostPostureAndCVEs.Status != statusObserved {
		t.Fatalf("HostPostureAndCVEs.Status = %q, want observed", resp.HostPostureAndCVEs.Status)
	}
	imgs := resp.HostPostureAndCVEs.RunningContainerImages
	if len(imgs) != 1 {
		t.Fatalf("RunningContainerImages len = %d, want 1", len(imgs))
	}
	got := imgs[0]
	if got.TaskUID != taskUID || got.ImageUID != imgUID || got.ImageDigest != digest ||
		got.CVECount != 2 || got.CriticalCount != 1 || got.HighCount != 1 || len(got.CVEs) != 2 {
		t.Fatalf("unexpected running container image: %+v", got)
	}
	if got.CVEs[0].CVEID != "CVE-2026-99999" || got.CVEs[0].FixAvailable == nil || !*got.CVEs[0].FixAvailable ||
		got.CVEs[0].ExploitAvailable == nil || !*got.CVEs[0].ExploitAvailable || got.CVEs[0].EPSSScore == nil || *got.CVEs[0].EPSSScore != 0.94 {
		t.Fatalf("unexpected top CVE: %+v", got.CVEs[0])
	}
}

func TestHostBlastRadiusRunningContainerImageCVEsRespectScopedGrants(t *testing.T) {
	t.Parallel()

	hostUID := "aws:123456789012:us-east-1:aws_ec2_instance:i-ecs-scoped"
	taskUID := "aws:123456789012:us-east-1:aws_ecs_task:task-scoped"
	imgUID := "oci:img-scoped"

	graph := &stubHostGraph{
		fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{
					"uid": hostUID, "resource_id": "i-ecs-scoped",
					"resource_type": "aws_ec2_instance", "account_id": "123456789012", "region": "us-east-1",
					"scope_id": "aws:123456789012:us-east-1:ec2",
				}}, nil
			case strings.Contains(cypher, "[:RUNS_ON]") && strings.Contains(cypher, "[:RUNS_IMAGE]"):
				return []map[string]any{{
					"task_uid": taskUID, "image_uid": imgUID,
					"image_digest": "sha256:" + strings.Repeat("f", 64),
				}}, nil
			case strings.Contains(cypher, "MATCH (img:ContainerImage {uid: img_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)") && strings.Contains(cypher, "AND NOT"):
				return []map[string]any{{"uid": "cloud_security_finding:ungranted"}}, nil
			default:
				return nil, nil
			}
		},
	}

	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: []string{"aws:123456789012:us-east-1:ec2"},
	})
	code, resp, _ := invokeServe(t, graph, `{"uid":"`+hostUID+`"}`, ctx)
	if code != http.StatusOK || !resp.Found {
		t.Fatalf("code=%d found=%v, want 200/true", code, resp.Found)
	}
	if len(resp.HostPostureAndCVEs.RunningContainerImages) != 1 || len(resp.HostPostureAndCVEs.RunningContainerImages[0].CVEs) != 0 {
		t.Fatalf("expected 1 image with 0 granted CVEs, got %+v", resp.HostPostureAndCVEs.RunningContainerImages)
	}
	if !slices.Contains(resp.WithheldSections, withheldActiveSecurityFindings) {
		t.Fatalf("WithheldSections = %v, want %q", resp.WithheldSections, withheldActiveSecurityFindings)
	}
}

func TestHostBlastRadiusContainerImageCVEsEPSSOrderingMultiImageIsolationAndECSTask(t *testing.T) {
	t.Parallel()

	// Verify Cypher strictly matches both 'aws_ecs_task' and 'ecs.task' and filters to vulnerability/CVE findings.
	if !strings.Contains(hostRunningContainerImagesCypher, "task.resource_type IN ['aws_ecs_task', 'ecs.task']") {
		t.Fatalf("hostRunningContainerImagesCypher must match ['aws_ecs_task', 'ecs.task']:\n%s", hostRunningContainerImagesCypher)
	}
	for name, q := range map[string]string{
		"unscoped":  hostContainerImageCVEsCypher,
		"scoped":    hostContainerImageCVEsScopedCypher,
		"ungranted": hostContainerImageCVEsUngrantedCypher,
	} {
		if !strings.Contains(q, "coalesce(f.cve_id, '') <> '' OR toLower(coalesce(f.category, '')) = 'vulnerability'") {
			t.Fatalf("%s query must filter strictly to vulnerability/CVE findings:\n%s", name, q)
		}
	}

	hostUID := "aws:123456789012:us-east-1:aws_ec2_instance:i-ecs-multi"
	imgA := "oci:img-a"
	imgB := "oci:img-b"

	var seenPerImageLimit int
	graph := &stubHostGraph{
		fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{
					"uid": hostUID, "resource_id": "i-ecs-multi",
					"resource_type": "aws_ec2_instance", "account_id": "123456789012", "region": "us-east-1",
					"scope_id": "aws:123456789012:us-east-1:ec2",
				}}, nil
			case strings.Contains(cypher, "[:RUNS_ON]") && strings.Contains(cypher, "[:RUNS_IMAGE]"):
				return []map[string]any{
					{
						"task_uid":     "aws:123456789012:us-east-1:ecs.task:task-a",
						"task_id":      "task-a",
						"image_uid":    imgA,
						"image_digest": "sha256:" + strings.Repeat("1", 64),
					},
					{
						"task_uid":     "aws:123456789012:us-east-1:aws_ecs_task:task-b",
						"task_id":      "task-b",
						"image_uid":    imgB,
						"image_digest": "sha256:" + strings.Repeat("2", 64),
					},
				}, nil
			case strings.Contains(cypher, "per_image_limit"):
				seenPerImageLimit, _ = params["per_image_limit"].(int)
				// Image A has 30 total CVEs (exact count preserved), top CVEs include lower-UID/lower-EPSS vs higher-UID/higher-EPSS.
				// Image B is NOT starved by Image A and returns its own exact count and CVE.
				return []map[string]any{
					{
						"image_uid":      imgA,
						"cve_count":      int64(30),
						"critical_count": int64(5),
						"high_count":     int64(12),
						"cves": []map[string]any{
							{
								"uid": "cloud_security_finding:aaa-low-epss", "cve_id": "CVE-2026-0001",
								"severity_label": "CRITICAL", "severity_rank": int64(5), "epss_score": float64(0.12),
							},
							{
								"uid": "cloud_security_finding:zzz-high-epss", "cve_id": "CVE-2026-0002",
								"severity_label": "CRITICAL", "severity_rank": int64(5), "epss_score": float64(0.97),
							},
							{
								"uid": "cloud_security_finding:mmm-mid-epss", "cve_id": "CVE-2026-0003",
								"severity_label": "CRITICAL", "severity_rank": int64(5), "epss_score": float64(0.55),
							},
						},
					},
					{
						"image_uid":      imgB,
						"cve_count":      int64(2),
						"critical_count": int64(0),
						"high_count":     int64(2),
						"cves": []map[string]any{
							{
								"uid": "cloud_security_finding:b-1", "cve_id": "CVE-2026-1001",
								"severity_label": "HIGH", "severity_rank": int64(4), "epss_score": float64(0.40),
							},
							{
								"uid": "cloud_security_finding:b-2", "cve_id": "CVE-2026-1002",
								"severity_label": "HIGH", "severity_rank": int64(4), "epss_score": float64(0.80),
							},
						},
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	// Request limit=2 so Image A's 3 returned CVEs are trimmed to 2 AND Image B still gets both its CVEs.
	code, resp, truthMeta := invokeServe(t, graph, `{"uid":"`+hostUID+`","limit":2}`, context.Background())
	if code != http.StatusOK || !resp.Found {
		t.Fatalf("code=%d found=%v, want 200/true", code, resp.Found)
	}
	if seenPerImageLimit != 3 {
		t.Fatalf("per_image_limit = %d, want 3 (limit+1)", seenPerImageLimit)
	}
	imgs := resp.HostPostureAndCVEs.RunningContainerImages
	if len(imgs) != 2 {
		t.Fatalf("RunningContainerImages len = %d, want 2", len(imgs))
	}
	byImg := map[string]RunningContainerImage{}
	for _, img := range imgs {
		byImg[img.ImageUID] = img
	}
	gotA := byImg[imgA]
	if gotA.CVECount != 30 || gotA.CriticalCount != 5 || gotA.HighCount != 12 {
		t.Fatalf("Image A exact counts lost: %+v, want (30, 5, 12)", gotA)
	}
	if len(gotA.CVEs) != 2 || gotA.CVEs[0].CVEID != "CVE-2026-0002" || gotA.CVEs[1].CVEID != "CVE-2026-0003" {
		t.Fatalf("Image A EPSSScore DESC order lost across trimming: %+v", gotA.CVEs)
	}
	gotB := byImg[imgB]
	if gotB.CVECount != 2 || gotB.HighCount != 2 || len(gotB.CVEs) != 2 {
		t.Fatalf("Image B starved or miscounted: %+v", gotB)
	}
	if gotB.CVEs[0].CVEID != "CVE-2026-1002" || gotB.CVEs[1].CVEID != "CVE-2026-1001" {
		t.Fatalf("Image B EPSSScore DESC order wrong: %+v", gotB.CVEs)
	}
	if !truthMeta.Truncated {
		t.Fatalf("expected truth.Truncated=true because Image A has 30 CVEs > limit=2")
	}
}

func TestHostBlastRadiusContainerImageCVEsBoundedAtMaxLimit(t *testing.T) {
	t.Parallel()

	hostUID := "aws:123456789012:us-east-1:aws_ec2_instance:i-ecs-maxlimit"
	imgA := "oci:img-max-a"
	imgB := "oci:img-max-b"

	var seenImageQueryLimit int
	var seenPerImageLimit int
	var seenImageLimit int

	makeCVEs := func(prefix string, count int) []map[string]any {
		out := make([]map[string]any, count)
		for i := 0; i < count; i++ {
			out[i] = map[string]any{
				"uid":            prefix + "-f-" + string(rune('a'+i)),
				"cve_id":         "CVE-2026-00" + string(rune('a'+i)),
				"severity_label": "HIGH",
				"severity_rank":  int64(4),
				"epss_score":     float64(count-i) / 100.0,
			}
		}
		return out
	}

	graph := &stubHostGraph{
		fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{
					"uid": hostUID, "resource_id": "i-ecs-maxlimit",
					"resource_type": "aws_ec2_instance", "account_id": "123456789012", "region": "us-east-1",
					"scope_id": "aws:123456789012:us-east-1:ec2",
				}}, nil
			case strings.Contains(cypher, "[:RUNS_ON]") && strings.Contains(cypher, "[:RUNS_IMAGE]"):
				seenImageQueryLimit, _ = params["limit"].(int)
				return []map[string]any{
					{
						"task_uid": "aws:123456789012:us-east-1:aws_ecs_task:t1", "task_id": "t1",
						"image_uid": imgA, "image_digest": "sha256:" + strings.Repeat("1", 64),
					},
					{
						"task_uid": "aws:123456789012:us-east-1:aws_ecs_task:t2", "task_id": "t2",
						"image_uid": imgB, "image_digest": "sha256:" + strings.Repeat("2", 64),
					},
				}, nil
			case strings.Contains(cypher, "per_image_limit"):
				seenPerImageLimit, _ = params["per_image_limit"].(int)
				seenImageLimit, _ = params["image_limit"].(int)
				return []map[string]any{
					{
						"image_uid":      imgA,
						"cve_count":      int64(15),
						"critical_count": int64(0),
						"high_count":     int64(15),
						"cves":           makeCVEs("a", 11),
					},
					{
						"image_uid":      imgB,
						"cve_count":      int64(2),
						"critical_count": int64(0),
						"high_count":     int64(2),
						"cves":           makeCVEs("b", 2),
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	code, resp, truthMeta := invokeServe(t, graph, `{"uid":"`+hostUID+`","limit":50}`, context.Background())
	if code != http.StatusOK || !resp.Found {
		t.Fatalf("code=%d found=%v, want 200/true", code, resp.Found)
	}
	if seenImageQueryLimit != MaxLimit+1 {
		t.Fatalf("image query limit = %d, want %d (MaxLimit+1)", seenImageQueryLimit, MaxLimit+1)
	}
	if seenImageLimit != 2 {
		t.Fatalf("image_limit = %d, want 2", seenImageLimit)
	}
	if seenPerImageLimit != maxPerImageCVELimit+1 {
		t.Fatalf("per_image_limit = %d, want %d (maxPerImageCVELimit+1, not MaxLimit+1=%d)", seenPerImageLimit, maxPerImageCVELimit+1, MaxLimit+1)
	}
	if len(resp.HostPostureAndCVEs.RunningContainerImages) != 2 {
		t.Fatalf("RunningContainerImages len = %d, want 2", len(resp.HostPostureAndCVEs.RunningContainerImages))
	}
	gotA := resp.HostPostureAndCVEs.RunningContainerImages[0]
	if gotA.CVECount != 15 {
		t.Fatalf("Image A CVECount = %d, want 15", gotA.CVECount)
	}
	if len(gotA.CVEs) != maxPerImageCVELimit {
		t.Fatalf("Image A CVEs len = %d, want %d (maxPerImageCVELimit)", len(gotA.CVEs), maxPerImageCVELimit)
	}
	if !truthMeta.Truncated {
		t.Fatalf("expected truth.Truncated=true when Image A has 15 CVEs exceeding maxPerImageCVELimit=%d", maxPerImageCVELimit)
	}
}
