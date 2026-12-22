// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChangedSinceOpenAPIDocumentsDeltaActiveOverlayContract(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(ChangedSince), ",") + "}"
	var doc map[string]struct {
		Get struct {
			Description string `json:"description"`
			Responses   map[string]struct {
				Content map[string]struct {
					Schema struct {
						Properties map[string]struct {
							Description string `json:"description"`
						} `json:"properties"`
					} `json:"schema"`
				} `json:"content"`
			} `json:"responses"`
		} `json:"get"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal ChangedSince OpenAPI fragment: %v", err)
	}

	pathSpec, ok := doc["/api/v0/freshness/changed-since"]
	if !ok {
		t.Fatal("missing /api/v0/freshness/changed-since path in ChangedSince fragment")
	}
	if !strings.Contains(pathSpec.Get.Description, "overlays the delta over its base full generation") {
		t.Fatalf("GET description missing delta-active overlay contract: %s", pathSpec.Get.Description)
	}
	props := pathSpec.Get.Responses["200"].Content["application/json"].Schema.Properties
	if !strings.Contains(props["current_is_delta"].Description, "freshness.detail") {
		t.Fatalf("current_is_delta description missing freshness.detail reference: %s", props["current_is_delta"].Description)
	}
	if !strings.Contains(props["unavailable_reason"].Description, "missing, retention-pruned, or unresolvable") {
		t.Fatalf("unavailable_reason description missing scoped base-refusal contract: %s", props["unavailable_reason"].Description)
	}
}
