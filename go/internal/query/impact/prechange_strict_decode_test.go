// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestPreChangeStrictDecodeRejectsUnknownField proves the custom
// UnmarshalJSON on preChangeImpactRequest cannot bypass strict decoding
// (#11766 review): both routes sharing the type 400 naming the field.
func TestPreChangeStrictDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "top level",
			body: `{"repo_id":"repo-1","changed_path":["a.go"]}`,
			want: "changed_path",
		},
		{
			// The DisallowUnknownFields decoder in UnmarshalJSON recurses
			// into changes items, so an undeclared item key 400s naming
			// the key (#11766 review round 2, PR #12278).
			name: "nested changes item",
			body: `{"repo_id":"repo-1","changes":[{"path":"a.go","status":"modified","statuz":"oops"}]}`,
			want: "statuz",
		},
	}
	for _, path := range []string{"/api/v0/impact/pre-change", "/api/v0/impact/developer-change-plan"} {
		for _, tc := range cases {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
				rec := serveImpactRequest(t, handler, path, tc.body)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
				}
				if !strings.Contains(rec.Body.String(), tc.want) {
					t.Fatalf("body does not name unknown field %q: %s", tc.want, rec.Body.String())
				}
			})
		}
	}
}
