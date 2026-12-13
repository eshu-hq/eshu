import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import {
  loadSbomAttachmentCount,
  loadSbomAttachmentInventory,
  loadSbomAttachmentsPage,
  loadSbomComponentsPage,
} from "./sbomWorkbench";

describe("sbomWorkbench API loaders", () => {
  const truth = {
    basis: "semantic_facts",
    capability: "supply_chain.sbom_attestation_attachments.aggregate",
    freshness: { state: "fresh" as const },
    level: "exact" as const,
    profile: "production",
  };

  it("loads attachment counts with scope query params and normalizes rollups", async () => {
    const seen: string[] = [];
    const client = {
      get: async (path: string) => {
        seen.push(path);
        return {
          data: {
            total_attachments: 12,
            by_attachment_status: { attached_verified: 9, attached_unverified: 3 },
            by_artifact_kind: { sbom: 8, attestation: 4 },
            scope: { repository_id: "repository:api" },
            missing_evidence: ["rekor_log_entry"],
          },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    const page = await loadSbomAttachmentCount(client, {
      repositoryId: "repository:api",
      artifactKind: "sbom",
    });
    expect(seen[0]).toBe(
      "/api/v0/supply-chain/sbom-attestations/attachments/count?repository_id=repository%3Aapi&artifact_kind=sbom",
    );
    expect(page.data.totalAttachments).toBe(12);
    expect(page.data.byAttachmentStatus).toEqual({ attached_verified: 9, attached_unverified: 3 });
    expect(page.data.byArtifactKind).toEqual({ sbom: 8, attestation: 4 });
    expect(page.data.missingEvidence).toEqual(["rekor_log_entry"]);
    expect(page.truth?.level).toBe("exact");
  });

  it("loads grouped inventory, drops blank buckets, and clamps bounds", async () => {
    const seen: string[] = [];
    const client = {
      get: async (path: string) => {
        seen.push(path);
        return {
          data: {
            group_by: "attachment_status",
            limit: 500,
            offset: 10000,
            truncated: true,
            next_offset: null,
            buckets: [
              { dimension: "attachment_status", value: "attached_verified", count: 7 },
              { dimension: "attachment_status", value: "", count: 2 },
            ],
          },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    const page = await loadSbomAttachmentInventory(client, {
      groupBy: "attachment_status",
      limit: 9999,
      offset: 99999,
    });
    expect(seen[0]).toContain("group_by=attachment_status&limit=500&offset=10000");
    expect(page.data.buckets).toEqual([
      { dimension: "attachment_status", value: "attached_verified", count: 7 },
    ]);
    expect(page.data.truncated).toBe(true);
    expect(page.data.nextOffset).toBeNull();
  });

  it("loads attachments with full SLSA, dependency, external ref, and keyset cursor", async () => {
    const seen: string[] = [];
    const client = {
      get: async (path: string) => {
        seen.push(path);
        return {
          data: {
            count: 1,
            limit: 25,
            truncated: true,
            next_cursor: { after_attachment_id: "att:1" },
            attachments: [
              {
                attachment_id: "att:1",
                subject_digest: "sha256:aaa",
                document_id: "stmt:1",
                document_digest: "sha256:ddd",
                attachment_status: "attached_verified",
                parse_status: "parsed",
                verification_status: "verified",
                verification_policy: "slsa-v1",
                artifact_kind: "attestation",
                format: "in-toto",
                spec_version: "1.0",
                canonical_writes: 2,
                component_count: 5,
                component_evidence: [{ component_id: "c1", name: "pkg", version: "1.0.0" }],
                dependency_relationship_count: 3,
                dependency_relationships: [
                  { from_component_id: "a", to_component_id: "b", relationship_type: "DEPENDS_ON" },
                ],
                external_reference_count: 1,
                external_references: [
                  {
                    component_id: "c1",
                    reference_type: "vcs",
                    reference_url: "https://example.test",
                  },
                ],
                slsa_provenance_predicate_type: "https://slsa.dev/provenance/v1",
                slsa_provenance_builder_id: "https://github.com/actions/runner/github-hosted",
                slsa_provenance_config_source_uri: "git+https://example.test/repo",
                slsa_provenance_config_source_entry_point: ".github/workflows/ci.yml",
                slsa_provenance_material_count: 2,
                slsa_provenance_materials: [
                  { uri: "git+https://example.test/repo", digest: { sha1: "abc" } },
                ],
                warning_summaries: ["warn-1"],
                warning_summary_count: 2,
                repository_ids: ["repository:demo"],
                service_ids: ["service:demo"],
                workload_ids: ["workload:demo"],
              },
            ],
          },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    const page = await loadSbomAttachmentsPage(client, {
      subjectDigest: "sha256:aaa",
      afterAttachmentId: "att:0",
      limit: 25,
    });
    expect(seen[0]).toContain("subject_digest=sha256%3Aaaa");
    expect(seen[0]).toContain("after_attachment_id=att%3A0");
    expect(page.data.nextAfterAttachmentId).toBe("att:1");
    const att = page.data.attachments[0]!;
    expect(att.componentEvidenceTruncated).toBe(true);
    expect(att.dependencyRelationshipsTruncated).toBe(true);
    expect(att.warningSummariesTruncated).toBe(true);
    expect(att.slsaProvenance?.builderId).toBe("https://github.com/actions/runner/github-hosted");
    expect(att.slsaProvenance?.materialsTruncated).toBe(true);
  });

  it("loads SBOM components with filter params and opaque next_cursor", async () => {
    const seen: string[] = [];
    const client = {
      get: async (path: string) => {
        seen.push(path);
        return {
          data: {
            count: 1,
            limit: 10,
            truncated: true,
            next_cursor: "eyJ2IjoxfQ",
            components: [
              {
                scope_id: "scope:1",
                document_id: "doc:1",
                component_key: "comp:1",
                package_name: "openssl",
                ecosystem: "apk",
                version: "3.1.4",
                licenses: ["Apache-2.0"],
                purl: "pkg:apk/alpine/openssl@3.1.4",
                subject_digest: "sha256:aaa",
                repository_ids: ["repository:checkout-service"],
                workload_ids: ["workload:checkout"],
                observed_at: "2026-01-15T12:00:00Z",
              },
            ],
          },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    const page = await loadSbomComponentsPage(client, {
      ecosystem: "apk",
      license: "Apache-2.0",
      limit: 10,
      cursor: "prev-cursor",
    });
    expect(seen[0]).toContain("ecosystem=apk");
    expect(seen[0]).toContain("license=Apache-2.0");
    expect(seen[0]).toContain("cursor=prev-cursor");
    expect(page.data.nextCursor).toBe("eyJ2IjoxfQ");
    expect(page.data.components[0]?.packageName).toBe("openssl");
  });

  it("rethrows caller AbortError untouched and formats Eshu envelope errors", async () => {
    const ac = new AbortController();
    ac.abort();
    const abortErr = new DOMException("Aborted", "AbortError");
    const abortClient = {
      get: async () => {
        throw abortErr;
      },
    } as unknown as EshuApiClient;
    await expect(loadSbomAttachmentCount(abortClient, {}, { signal: ac.signal })).rejects.toBe(
      abortErr,
    );

    const envClient = {
      get: async () => ({
        data: null,
        error: { code: "unsupported_capability", message: "requires Postgres read model" },
        truth: null,
      }),
    } as unknown as EshuApiClient;
    await expect(loadSbomComponentsPage(envClient)).rejects.toThrow(
      "unsupported_capability: requires Postgres read model",
    );
  });
});
