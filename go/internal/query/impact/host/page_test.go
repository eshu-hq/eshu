// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

const pageTestHostUID = "aws:111122223333:us-east-1:aws_ec2_instance:i-001"

// pagedFindingsGraph serves a resolved host and five active findings in
// descending severity, honoring the findings read's $limit.
func pagedFindingsGraph() *stubHostGraph {
	findings := make([]map[string]any, 0, 5)
	for i := range 5 {
		findings = append(findings, map[string]any{
			"uid": fmt.Sprintf("cloud_security_finding:f-%d", i), "source_service": "guardduty",
			"finding_id": fmt.Sprintf("gd-%d", i), "severity_label": "HIGH", "severity_rank": int64(5 - i),
			"record_state": "ACTIVE", "scope_id": "scope-a", "matched_resource_uid": pageTestHostUID,
		})
	}
	return &stubHostGraph{fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
		switch {
		case strings.Contains(cypher, "imds_v2_required"):
			return []map[string]any{{"uid": pageTestHostUID, "resource_id": "i-001", "resource_type": "aws_ec2_instance"}}, nil
		case strings.Contains(cypher, "<-[:AFFECTS]-(f:CloudSecurityFinding)"):
			limit, _ := params["limit"].(int)
			if limit > len(findings) {
				limit = len(findings)
			}
			return findings[:limit], nil
		default:
			return nil, nil
		}
	}}
}

func findingUIDs(resp Response) []string {
	uids := make([]string, 0, len(resp.ActiveSecurityFindings.Findings))
	for _, finding := range resp.ActiveSecurityFindings.Findings {
		uids = append(uids, finding.UID)
	}
	return uids
}

// TestServeAppliesSectionOffset is the #12741 continuation contract for the
// host dossier: every section reads offset+limit rows, the same offset window
// is cut from every section list, and the page emits next_offset and the
// canonical offset pagination block.
func TestServeAppliesSectionOffset(t *testing.T) {
	t.Parallel()

	graph := pagedFindingsGraph()
	code, resp, _ := invokeServe(t, graph, `{"uid":"`+pageTestHostUID+`","limit":2,"offset":2}`, nil)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if got := strings.Join(findingUIDs(resp), ","); got != "cloud_security_finding:f-2,cloud_security_finding:f-3" {
		t.Fatalf("findings page = %s, want f-2,f-3", got)
	}
	if resp.Query.Offset != 2 || resp.Query.Limit != 2 {
		t.Fatalf("query echo = %+v, want limit 2 offset 2", resp.Query)
	}
	if resp.NextOffset == nil || *resp.NextOffset != 4 {
		t.Fatalf("next_offset = %v, want 4", resp.NextOffset)
	}
	if !resp.Pagination.HasMore || resp.Pagination.Mode != pagination.ModeOffset || fmt.Sprint(resp.Pagination.NextArgs["offset"]) != "4" {
		t.Fatalf("pagination = %+v, want has_more with next offset 4", resp.Pagination)
	}
	for _, call := range graph.calls {
		if strings.Contains(call.cypher, "<-[:AFFECTS]-(f:CloudSecurityFinding)") && call.params["limit"] != 5 {
			t.Fatalf("findings read limit = %#v, want offset+limit+1 = 5", call.params["limit"])
		}
	}

	_, last, _ := invokeServe(t, pagedFindingsGraph(), `{"uid":"`+pageTestHostUID+`","limit":2,"offset":4}`, nil)
	if got := strings.Join(findingUIDs(last), ","); got != "cloud_security_finding:f-4" {
		t.Fatalf("last findings page = %s, want f-4", got)
	}
	if last.NextOffset != nil || last.Pagination.HasMore {
		t.Fatalf("last page next_offset=%v pagination=%+v, want no continuation", last.NextOffset, last.Pagination)
	}
}

func TestServeRejectsOutOfRangeOffset(t *testing.T) {
	t.Parallel()

	for _, offset := range []int{-1, MaxOffset + 1} {
		code, _, _ := invokeServe(t, pagedFindingsGraph(), fmt.Sprintf(`{"uid":"%s","offset":%d}`, pageTestHostUID, offset), nil)
		if code != http.StatusBadRequest {
			t.Fatalf("offset=%d status = %d, want 400", offset, code)
		}
	}
}

// TestAttachPageStopsAtMaxOffset proves the dossier continuation never names
// an offset validateRequest would reject.
func TestAttachPageStopsAtMaxOffset(t *testing.T) {
	t.Parallel()

	var past Response
	attachPage(&past, 10, MaxOffset-5, 10, true)
	if past.NextOffset != nil || past.Pagination.NextArgs != nil || !past.Pagination.HasMore {
		t.Fatalf("page past the cap = next_offset %v next_args %v has_more %v, want nil, nil, true",
			past.NextOffset, past.Pagination.NextArgs, past.Pagination.HasMore)
	}

	var atCap Response
	attachPage(&atCap, 10, MaxOffset-10, 10, true)
	if atCap.NextOffset == nil || *atCap.NextOffset != MaxOffset {
		t.Fatalf("next_offset at the cap = %v, want %d", atCap.NextOffset, MaxOffset)
	}
}
