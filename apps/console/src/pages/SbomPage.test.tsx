import { render, screen, waitFor, fireEvent } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { SbomPage } from "./SbomPage";
import type { EshuApiClient } from "../api/client";

// SbomPage surfaces the existing SBOM/attestation read models. The render tests
// cover the live browse -> drilldown path and the unavailable state, so the page
// never shows a fabricated zero when the capability is off.
describe("SbomPage", () => {
  const truth = {
    profile: "production",
    level: "exact",
    capability: "x",
    freshness: { state: "fresh" },
  };

  function liveClient(): EshuApiClient {
    return {
      get: async (path: string) => {
        if (path.includes("/attachments/count")) {
          return {
            data: {
              total_attachments: 148,
              by_attachment_status: { attached_verified: 100, attached_parse_only: 48 },
              by_artifact_kind: { sbom: 120, attestation: 28 },
            },
            error: null,
            truth,
          };
        }
        if (path.includes("/attachments/inventory")) {
          return {
            data: {
              group_by: "subject_digest",
              truncated: false,
              buckets: [
                {
                  dimension: "subject_digest",
                  value: "sha256:abcdef0123456789abcdef0123456789",
                  count: 2,
                },
              ],
            },
            error: null,
            truth,
          };
        }
        if (path.includes("/attachments?subject_digest=")) {
          return {
            data: {
              truncated: false,
              attachments: [
                {
                  attachment_id: "att_1",
                  subject_digest: "sha256:abcdef0123456789abcdef0123456789",
                  attachment_status: "attached_verified",
                  artifact_kind: "sbom",
                  component_count: 1,
                  component_evidence: [
                    {
                      component_id: "c1",
                      name: "lodash",
                      version: "4.17.21",
                      purl: "pkg:npm/lodash@4.17.21",
                    },
                  ],
                  repository_ids: ["repo_42"],
                  workload_ids: [],
                  service_ids: [],
                  missing_evidence: ["image_referrer_evidence"],
                  source_freshness: "active",
                },
              ],
            },
            error: null,
            truth,
          };
        }
        return { data: {}, error: null, truth: null };
      },
    } as unknown as EshuApiClient;
  }

  it("renders the count rollup and a subject browse, then drills into provenance", async () => {
    render(<SbomPage client={liveClient()} />);

    expect(screen.getByRole("heading", { name: "SBOM & Attestations" })).toBeInTheDocument();
    expect(screen.getByLabelText("SBOM evidence workbench")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText("148")).toBeInTheDocument());
    expect(screen.getByText("100/148")).toBeInTheDocument();

    const subjectCell = await screen.findByText(/sha256:abcdef0123/);
    fireEvent.click(subjectCell);

    // drilldown shows the attachment status, repository provenance, and missing hop
    expect(await screen.findByText("attached_verified")).toBeInTheDocument();
    expect(screen.getByText("repo_42")).toBeInTheDocument();
    expect(screen.getByText("image_referrer_evidence")).toBeInTheDocument();
    expect(screen.getByText(/lodash@4.17.21/)).toBeInTheDocument();
  });

  it("shows an unavailable state when the endpoints fail, never a fabricated zero", async () => {
    const downClient = {
      get: async () => {
        throw new Error("capability off");
      },
    } as unknown as EshuApiClient;
    render(<SbomPage client={downClient} />);

    await waitFor(() =>
      expect(screen.getByText(/requires the sbom-attestation collector/)).toBeInTheDocument(),
    );
    // the unavailable state surfaces "API not available" (tile sub + panel sub)
    // and shows em-dashes rather than a fabricated 0.
    expect(screen.getAllByText("API not available").length).toBeGreaterThan(0);
    expect(screen.getAllByText("—").length).toBeGreaterThan(0);
  });

  it("renders the 3 workbench tabs with keyboard navigation and handles an undefined client", () => {
    render(<SbomPage />);
    const tabs = screen.getAllByRole("tab");
    expect(tabs).toHaveLength(3);
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(tabs[0]!, { key: "ArrowRight" });
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(tabs[1]!, { key: "End" });
    expect(tabs[2]).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(tabs[2]!, { key: "Home" });
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
    expect(screen.getAllByText("API not available").length).toBeGreaterThan(0);
  });

  it("formats large SBOM attachment totals with compact fmt notation", async () => {
    const bigClient = {
      get: async (path: string) => {
        if (path.includes("/attachments/count")) {
          return {
            data: {
              total_attachments: 2660,
              by_attachment_status: { attached_verified: 1500 },
              by_artifact_kind: { sbom: 1800, attestation: 1200 },
            },
            error: null,
            truth,
          };
        }
        return {
          data: { group_by: "subject_digest", truncated: false, buckets: [] },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    render(<SbomPage client={bigClient} />);
    expect(await screen.findByText("2.7k")).toBeInTheDocument();
    expect(screen.getByText("1.5k/2.7k")).toBeInTheDocument();
    expect(screen.getByText("1.8k")).toBeInTheDocument();
    expect(screen.getByText("1.2k")).toBeInTheDocument();
  });

  it("renders Studio header and Bento posture without raw endpoint subtitles and resolves human repo selection", async () => {
    const requestedPaths: string[] = [];
    const client = {
      get: async (path: string) => {
        requestedPaths.push(path);
        if (path.includes("/attachments/count")) {
          return {
            data: {
              total_attachments: 2,
              by_attachment_status: { attached_verified: 2 },
              by_artifact_kind: { sbom: 1, attestation: 1 },
            },
            error: null,
            truth,
          };
        }
        return {
          data: { group_by: "subject_digest", truncated: false, buckets: [] },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    const { container } = render(
      <SbomPage
        client={client}
        repositories={[
          { id: "repository:r_pay123", name: "payments-api", repoSlug: "acme/payments-api" },
        ]}
      />,
    );

    expect(await screen.findByText("Supply Chain · SBOM & Attestations")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "SBOM attestation posture" })).toBeInTheDocument();
    expect(screen.getByText("policy-verified attachments")).toBeInTheDocument();
    expect(screen.getByText("in-toto attestations")).toBeInTheDocument();
    expect(container.textContent).not.toContain(
      "GET /api/v0/supply-chain/sbom-attestations/attachments",
    );

    const repoInput = screen.getByRole("combobox", { name: "Repository scope filter" });
    fireEvent.focus(repoInput);
    fireEvent.mouseDown(await screen.findByRole("option", { name: /payments-api/i }));
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() =>
      expect(requestedPaths.some((p) => p.includes("repository_id=repository%3Ar_pay123"))).toBe(
        true,
      ),
    );
  });
});
