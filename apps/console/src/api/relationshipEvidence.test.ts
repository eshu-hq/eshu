import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import {
  findEdgeEvidenceSummary,
  loadRelationshipEvidenceDrilldown,
  loadRepositoryDependencyEvidence,
} from "./relationshipEvidence";

describe("relationshipEvidence", () => {
  it("loads and matches repository dependency evidence summaries by target and verb", async () => {
    const client = {
      get: async () => ({
        data: {
          dependencies: [
            {
              confidence: 0.92,
              evidence_count: 3,
              evidence_kinds: ["package_manifest"],
              evidence_type: "package_manifest",
              rationale: "Referenced in package.json",
              resolved_id: "rel-1",
              target_id: "repository:r_target",
              target_name: "shared-lib",
              type: "DEPENDS_ON",
            },
          ],
        },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;

    const rows = await loadRepositoryDependencyEvidence(client, "repository:r_src");
    expect(rows).toHaveLength(1);
    const matched = findEdgeEvidenceSummary(rows, {
      target: "shared-lib",
      targetId: "repository:r_target",
      verb: "DEPENDS_ON",
    });
    expect(matched?.resolvedId).toBe("rel-1");
    expect(matched?.rationale).toBe("Referenced in package.json");
  });

  it("extracts deduplicated file citations from evidence_preview items", async () => {
    const client = {
      get: async () => ({
        data: {
          confidence: 0.95,
          evidence_count: 2,
          evidence_kinds: ["github_actions"],
          evidence_preview: [
            {
              confidence: 0.95,
              details: {
                workflow_path: ".github/workflows/deploy.yml",
                line_number: 42,
                workflow_ref: "org/workflows/.github/workflows/ci.yml@main",
              },
              kind: "github_actions",
            },
            {
              confidence: 0.95,
              details: {
                workflow_path: ".github/workflows/deploy.yml",
                line_number: 42,
                workflow_ref: "org/workflows/.github/workflows/ci.yml@main",
              },
              kind: "github_actions",
            },
          ],
          rationale: "Reusable workflow reference",
          resolved_id: "rel-2",
        },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;

    const drilldown = await loadRelationshipEvidenceDrilldown(client, "rel-2");
    expect(drilldown.citations).toHaveLength(1);
    expect(drilldown.citations[0]).toMatchObject({
      filePath: ".github/workflows/deploy.yml",
      kind: "github_actions",
      lineNumber: 42,
      matchedValue: "org/workflows/.github/workflows/ci.yml@main",
    });
  });

  it("rejects empty resolvedId before issuing an HTTP request", async () => {
    let called = false;
    const client = {
      get: async () => {
        called = true;
        return { data: {}, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    await expect(loadRelationshipEvidenceDrilldown(client, "   ")).rejects.toThrow(
      "resolvedId is required",
    );
    expect(called).toBe(false);
  });
});
