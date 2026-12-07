// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychainevidencetools

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteDefaultsAndForwardsAdvisoryEvidenceDetail(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		detail any
		want   string
	}{
		{name: "absent", detail: nil, want: "summary"},
		{name: "empty", detail: "", want: "summary"},
		{name: "whitespace-only", detail: " \t\n ", want: "summary"},
		{name: "non-string", detail: 42, want: "summary"},
		{name: "explicit summary", detail: "summary", want: "summary"},
		{name: "explicit handles", detail: "handles", want: "handles"},
		{name: "explicit full", detail: "full", want: "full"},
		{name: "padded value forwarded verbatim", detail: " summary ", want: " summary "},
		{name: "invalid forwarded verbatim", detail: "invalid", want: "invalid"},
	} {
		args := routecontract.Arguments{"cve_id": "CVE-2026-0001"}
		if tt.detail != nil {
			args["detail"] = tt.detail
		}
		request, handled := Route("list_advisory_evidence", args)
		if !handled {
			t.Fatalf("%s: Route handled = false, want true", tt.name)
		}
		if got := request.Query["detail"]; got != tt.want {
			t.Errorf("%s: detail = %q, want %q", tt.name, got, tt.want)
		}
	}

	// No sibling route in the family reads detail.
	for _, toolName := range []string{
		"get_vulnerability_scanner_read_contract",
		"list_sbom_attestation_attachments",
		"count_sbom_attestation_attachments",
		"get_sbom_attestation_attachment_inventory",
	} {
		request, handled := Route(toolName, routecontract.Arguments{"detail": "handles"})
		if !handled {
			t.Fatalf("Route(%s) handled = false, want true", toolName)
		}
		if value, present := request.Query["detail"]; present {
			t.Errorf("Route(%s) carries detail = %q, want absent", toolName, value)
		}
	}
}
