// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/openapi"
	"github.com/eshu-hq/eshu/go/internal/query/toolcatalog"
)

// TestDeadIaCPublicBoundTextMatchesTheConstants keeps every client-facing
// statement of a dead-IaC bound in step with the enforced constant, so a
// bound change cannot leave the error body or the published contract naming
// the old number. Each statement is checked on its own: a right number in one
// description must not cover a wrong one in another. Prose docs are not read
// here: a test input must stay in the lockstep manifest, which would cost every
// docs-only change.
func TestDeadIaCPublicBoundTextMatchesTheConstants(t *testing.T) {
	t.Parallel()

	var spec struct {
		Paths map[string]struct {
			Post struct {
				Description string `json:"description"`
				RequestBody struct {
					Content map[string]struct {
						Schema struct {
							Properties map[string]struct {
								Description string `json:"description"`
							} `json:"properties"`
						} `json:"schema"`
					} `json:"content"`
				} `json:"requestBody"`
				Responses map[string]struct {
					Description string `json:"description"`
				} `json:"responses"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(openapi.Spec()), &spec); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	post := spec.Paths["/api/v0/iac/dead"].Post

	var toolDescription, toolRepoIDs string
	for _, tool := range toolcatalog.ReadOnlyTools() {
		if tool.Name != "find_dead_iac" {
			continue
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshal find_dead_iac input schema: %v", err)
		}
		var schema struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("unmarshal find_dead_iac input schema: %v", err)
		}
		toolDescription, toolRepoIDs = tool.Description, schema.Properties["repo_ids"].Description
	}

	body := fmt.Sprintf("%d MiB", deadIaCRequestMaxBytes>>20)
	content := fmt.Sprintf("%d MiB", deadIaCContentMaxBytes>>20)
	selectors := deadIaCMaxRepoIDs

	filesLimit := groupThousands(deadFileLimit)

	for _, statement := range []struct {
		name  string
		text  string
		wants []string
	}{
		{"422 content-budget error body", deadIaCContentBudgetMessage, []string{"the " + content + " analysis budget"}},
		{"422 file-limit error body", deadIaCFileLimitMessage, []string{"the " + filesLimit + " files per repository limit"}},
		{"OpenAPI operation description", post.Description, []string{
			"limited to " + body + ";",
			fmt.Sprintf("At most %d repository selectors", selectors),
			"at most " + content + " of IaC file content, plus the one file that crosses that budget",
			"at most " + filesLimit + " files per repository",
		}},
		{"OpenAPI repo_ids description", post.RequestBody.Content["application/json"].Schema.Properties["repo_ids"].Description, []string{
			fmt.Sprintf("at most %d repository selectors", selectors),
		}},
		{"OpenAPI 422 description", post.Responses["422"].Description, []string{
			"the " + content + " IaC content budget",
			"more than " + filesLimit + " files",
		}},
		{"MCP tool description", toolDescription, []string{
			"the " + content + " analysis budget",
			"more than " + filesLimit + " files",
		}},
		{"MCP repo_ids description", toolRepoIDs, []string{fmt.Sprintf("at most %d selectors", selectors)}},
	} {
		for _, want := range statement.wants {
			if !strings.Contains(statement.text, want) {
				t.Errorf("%s does not state %q: %q", statement.name, want, statement.text)
			}
		}
	}
}

// groupThousands writes n the way the published text does: 10000 as "10,000".
func groupThousands(n int) string {
	digits := strconv.Itoa(n)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}
