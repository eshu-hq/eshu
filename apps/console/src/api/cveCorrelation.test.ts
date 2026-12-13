import { describe, expect, it, vi } from "vitest";

import { EshuApiHttpError, type EshuApiClient } from "./client";
import { loadAdvisoryCveCorrelation } from "./cveCorrelation";

describe("loadAdvisoryCveCorrelation", () => {
  it("normalizes all six stages, missing bridges, summary, and truth envelope", async () => {
    const get = vi.fn(async (path: string) => {
      expect(path).toBe("/api/v0/security/cve/CVE-2025-55182/correlation");
      return {
        data: {
          cve_id: "CVE-2025-55182",
          vulnerability: {
            cve_id: "CVE-2025-55182",
            canonical_ids: ["CVE-2025-55182"],
            ghsa_ids: ["GHSA-demo-55182"],
            osv_ids: ["OSV-2025-55182"],
            severity_label: "CRITICAL",
            cvss_score: 9.8,
            cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
            epss_probability: "0.942",
            epss_percentile: "0.998",
            known_exploited: true,
            kev_date_added: "2025-12-05",
            kev_due_date: "2025-12-26",
            sources: ["nvd", "ghsa"],
            fixed_versions: ["19.0.1"],
          },
          code_impact: [
            {
              finding_id: "f-1",
              repository_id: "repository:checkout",
              repository_name: "acme/checkout-service",
              package_name: "react-server-dom",
              ecosystem: "npm",
              observed_version: "19.0.0",
              fixed_version: "19.0.1",
              impact_status: "affected_exact",
              priority_bucket: "P0",
              priority_score: 98,
              known_exploited: true,
              runtime_reachability: "deployed_active",
              subject_digest: "sha256:aaaa",
              image_ref: "ghcr.io/acme/checkout:1.0",
              workload_ids: ["wl:checkout"],
              environments: ["prod"],
            },
          ],
          security_alerts: [
            {
              reconciliation_id: "rec-1",
              provider: "github_dependabot",
              provider_alert_id: "42",
              provider_state: "open",
              repository_id: "repository:checkout",
              repository_name: "acme/checkout-service",
              package_name: "react-server-dom",
              manifest_path: "package-lock.json",
              severity: "CRITICAL",
              reconciliation_status: "matched",
              source_url: "https://github.com/acme/checkout/security/dependabot/42",
            },
          ],
          containers_and_sboms: {
            container_images: [
              {
                identity_id: "img-1",
                digest: "sha256:aaaa",
                image_ref: "ghcr.io/acme/checkout:1.0",
                source_repository_ids: ["repository:checkout"],
                source_revision: "abc1234",
                outcome: "exact",
              },
            ],
            sbom_attachments: [
              {
                attachment_id: "sbom-1",
                subject_digest: "sha256:aaaa",
                attachment_status: "verified",
                verification_status: "verified",
                artifact_kind: "sbom",
                format: "cyclonedx",
                component_count: 142,
              },
            ],
          },
          cloud_runtime: [
            {
              uid: "cf-1",
              provider: "aws",
              source_service: "inspector2",
              account_id: "111111111111",
              account_name: "prod",
              region: "us-east-1",
              finding_id: "insp-1",
              finding_type: "PACKAGE_VULNERABILITY",
              severity_label: "CRITICAL",
              record_state: "ACTIVE",
              title: "CVE-2025-55182 in checkout container",
              affected_resources: [{ resource_id: "i-demo0001" }],
            },
          ],
          blast_radius: [
            {
              finding_uid: "tc-1",
              rule_id: "internet-exposed-admin-host",
              title: "Internet-exposed host",
              severity: "CRITICAL",
              risk_score: 92,
              factor_count: 3,
              host_uid: "aws:ec2:i-demo0001",
              account_id: "111111111111",
              region: "us-east-1",
            },
          ],
          missing_bridges: [
            {
              stage: "runtime_workload",
              code: "no_k8s_workload_link",
              detail: "No verified k8s workload link",
            },
          ],
          summary: {
            code_repos_count: 1,
            alerts_count: 1,
            container_images_count: 1,
            sbom_attachments_count: 1,
            cloud_findings_count: 1,
            cloud_accounts: ["111111111111"],
            toxic_hosts_count: 1,
            correlates_code_and_cloud: true,
          },
          scoped: false,
        },
        error: null,
        truth: {
          capability: "security.cve.correlation",
          freshness: { state: "fresh" as const },
          level: "exact" as const,
          profile: "production" as const,
        },
      };
    });
    const client = { get } as unknown as EshuApiClient;

    const controller = new AbortController();
    const result = await loadAdvisoryCveCorrelation(client, "cve-2025-55182", {
      signal: controller.signal,
    });

    expect(get).toHaveBeenCalledWith("/api/v0/security/cve/CVE-2025-55182/correlation", {
      signal: controller.signal,
    });
    expect(result.cveId).toBe("CVE-2025-55182");
    expect(result.vulnerability?.knownExploited).toBe(true);
    expect(result.codeImpact).toHaveLength(1);
    expect(result.securityAlerts[0]?.sourceUrl).toBe(
      "https://github.com/acme/checkout/security/dependabot/42",
    );
    expect(result.containersAndSboms.containerImages).toHaveLength(1);
    expect(result.containersAndSboms.sbomAttachments[0]?.componentCount).toBe(142);
    expect(result.cloudRuntime[0]?.affectedResourceIds).toEqual(["i-demo0001"]);
    expect(result.blastRadius[0]?.riskScore).toBe(92);
    expect(result.missingBridges).toHaveLength(1);
    expect(result.summary.correlatesCodeAndCloud).toBe(true);
    expect(result.truth?.level).toBe("exact");
  });

  it("rethrows caller AbortError untouched and surfaces clear HTTP 400/501/503/timeout messages", async () => {
    const controller = new AbortController();
    const abortErr = new DOMException("tab switched", "AbortError");
    controller.abort(abortErr);
    const abortClient = {
      get: async () => {
        throw abortErr;
      },
    } as unknown as EshuApiClient;
    await expect(
      loadAdvisoryCveCorrelation(abortClient, "CVE-2025-55182", { signal: controller.signal }),
    ).rejects.toBe(abortErr);

    const err503 = {
      get: async () => {
        throw new EshuApiHttpError(503, {
          code: "backend_unavailable",
          message: "supports backfill running",
        });
      },
    } as unknown as EshuApiClient;
    await expect(loadAdvisoryCveCorrelation(err503, "CVE-2025-55182")).rejects.toThrow(
      "HTTP 503: supports backfill running",
    );

    const timeoutClient = {
      get: async () => {
        throw new DOMException("Eshu API request timed out after 15000ms", "TimeoutError");
      },
    } as unknown as EshuApiClient;
    await expect(loadAdvisoryCveCorrelation(timeoutClient, "CVE-2025-55182")).rejects.toThrow(
      "Eshu API request timed out after 15000ms",
    );
  });
});
