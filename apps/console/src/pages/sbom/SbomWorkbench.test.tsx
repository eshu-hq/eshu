import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { createDemoApiClient } from "../../api/demoClient";
import { SbomPage } from "../SbomPage";

function renderInRouter(client: EshuApiClient, initialEntry = "/sbom") {
  return render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <SbomPage client={client} sourceLabel="demo" />
    </MemoryRouter>,
  );
}

describe("SBOM & Attestations Workbench", () => {
  it("renders Tab 1 counts, subjects, SLSA provenance, dependency relationships, and service links", async () => {
    renderInRouter(createDemoApiClient());

    await waitFor(() => expect(screen.getByText("3/5")).toBeInTheDocument());
    expect(screen.getByText("3 subjects")).toBeInTheDocument();

    const firstRow = await screen.findByText(/sha256:abc1234567890def/);
    fireEvent.click(firstRow);

    expect(await screen.findByTestId("sbom-slsa-provenance")).toBeInTheDocument();
    expect(screen.getByText("https://github.com/actions/runner/github-hosted")).toBeInTheDocument();
    expect(screen.getByText(/Dependency relationships \(2\)/)).toBeInTheDocument();
    expect(screen.getByText(/External references \(1\)/)).toBeInTheDocument();

    // Verifies leading "service:" prefix is stripped for /service-report/:name
    const svcLinks = screen.getAllByRole("link", { name: "service:checkout-service" });
    expect(svcLinks[0]?.getAttribute("href")).toBe("/service-report/checkout-service");

    const imgLinks = screen.getAllByRole("link", { name: "Open in Images" });
    expect(imgLinks[0]?.getAttribute("href")).toContain("/images?tab=identities&digest=");
  });

  it("supports group_by switching and ignores unknown buckets", async () => {
    const customClient = {
      get: async (path: string) => {
        if (path.includes("/attachments/count")) {
          return {
            data: {
              total_attachments: 2,
              by_attachment_status: { attached_verified: 1 },
              by_artifact_kind: { sbom: 2 },
            },
            error: null,
            truth: {
              profile: "production",
              level: "exact",
              capability: "sbom",
              freshness: { state: "fresh" },
            },
          };
        }
        if (path.includes("/attachments/inventory")) {
          const isStatus = path.includes("group_by=attachment_status");
          return {
            data: {
              group_by: isStatus ? "attachment_status" : "subject_digest",
              truncated: false,
              buckets: isStatus
                ? [
                    { dimension: "attachment_status", value: "unknown", count: 1 },
                    { dimension: "attachment_status", value: "attached_verified", count: 1 },
                  ]
                : [{ dimension: "subject_digest", value: "sha256:1234", count: 1 }],
            },
            error: null,
            truth: {
              profile: "production",
              level: "exact",
              capability: "sbom",
              freshness: { state: "fresh" },
            },
          };
        }
        return { data: { attachments: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    renderInRouter(customClient);
    await waitFor(() => expect(screen.getByText("1 subjects")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Group inventory by"), {
      target: { value: "attachment_status" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    expect(await screen.findByText("unknown")).toBeInTheDocument();
    // Clicking "unknown" must not pivot away from attachment_status view
    fireEvent.click(screen.getByText("unknown"));
    expect(screen.getByText("2 buckets")).toBeInTheDocument();
  });

  it("shows anchor prompt on Tab 2 when unscoped and loads scoped attachments with inspector", async () => {
    renderInRouter(createDemoApiClient(), "/sbom?tab=attachments");

    expect(await screen.findByTestId("sbom-attachments-anchor-prompt")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Attachments repository ID"), {
      target: { value: "repository:payments-api" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Search attachments" }));

    expect((await screen.findAllByText("att:payments:01-sbom")).length).toBeGreaterThan(0);
    expect(screen.getByText("att:payments:02-attest")).toBeInTheDocument();

    const inspectButtons = screen.getAllByRole("button", { name: "Inspect" });
    fireEvent.click(inspectButtons[1]!);
    expect(await screen.findByText("rekor_log_entry")).toBeInTheDocument();
    expect(screen.getByText("transparency log proof missing")).toBeInTheDocument();
  });

  it("loads Tab 3 SBOM Components, filters, cursor-pages, inspects, and pivots to Tab 2", async () => {
    renderInRouter(createDemoApiClient(), "/sbom?tab=components&limit=2");

    expect(await screen.findByTestId("sbom-components-tab")).toBeInTheDocument();
    expect(await screen.findByText("2 components (page 1)")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(await screen.findByText("2 components (page 2)")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "First page" }));
    expect(await screen.findByText("2 components (page 1)")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Component ecosystem"), {
      target: { value: "golang" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(await screen.findByText("golang.org/x/net@v0.26.0")).toBeInTheDocument();

    const inspectButtons = screen.getAllByRole("button", { name: "Inspect" });
    fireEvent.click(inspectButtons[0]!);
    expect(await screen.findByTestId("sbom-component-inspector")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Inspect subject attachments" }));
    expect(await screen.findByTestId("sbom-attachments-tab")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "SBOM attachments table" })).toHaveAttribute(
      "tabindex",
      "0",
    );
    expect((await screen.findAllByText("att:payments:01-sbom")).length).toBeGreaterThan(0);
    expect(screen.queryByText(/GET \/api\/v0\/supply-chain\/sbom-/)).not.toBeInTheDocument();
  });

  it("renders attachment detail error and retry affordance cleanly", async () => {
    let calls = 0;
    const flakyClient = {
      get: async (path: string) => {
        if (path.includes("/attachments/count")) {
          return {
            data: {
              total_attachments: 1,
              by_attachment_status: { attached_verified: 1 },
              by_artifact_kind: { sbom: 1 },
            },
            error: null,
            truth: {
              profile: "production",
              level: "exact",
              capability: "sbom",
              freshness: { state: "fresh" },
            },
          };
        }
        if (path.includes("/attachments/inventory")) {
          return {
            data: {
              group_by: "subject_digest",
              truncated: false,
              buckets: [{ dimension: "subject_digest", value: "sha256:9999", count: 1 }],
            },
            error: null,
            truth: {
              profile: "production",
              level: "exact",
              capability: "sbom",
              freshness: { state: "fresh" },
            },
          };
        }
        calls += 1;
        if (calls === 1) throw new Error("read timeout");
        return {
          data: {
            attachments: [
              {
                attachment_id: "att:ok",
                subject_digest: "sha256:9999",
                attachment_status: "attached_verified",
                artifact_kind: "sbom",
                component_count: 0,
              },
            ],
            truncated: false,
          },
          error: null,
          truth: {
            profile: "production",
            level: "exact",
            capability: "sbom",
            freshness: { state: "fresh" },
          },
        };
      },
    } as unknown as EshuApiClient;

    renderInRouter(flakyClient);
    fireEvent.click(await screen.findByText("sha256:9999"));
    expect(
      await screen.findByText("Attachment detail unavailable from this source."),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId("sbom-attachment-card")).toBeInTheDocument();
  });

  it("supports keyset Load more attachments and surfaces Load-more errors with retry", async () => {
    let page2Calls = 0;
    const pagedClient = {
      get: async (path: string) => {
        const truth = {
          profile: "production",
          level: "exact" as const,
          capability: "sbom",
          freshness: { state: "fresh" as const },
        };
        if (path.includes("/attachments/count")) {
          return {
            data: {
              total_attachments: 2,
              by_attachment_status: { attached_verified: 2 },
              by_artifact_kind: { sbom: 2 },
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
              buckets: [{ dimension: "subject_digest", value: "sha256:paged", count: 2 }],
            },
            error: null,
            truth,
          };
        }
        if (path.includes("after_attachment_id=att%3Ap1")) {
          page2Calls += 1;
          if (page2Calls === 1) throw new Error("page 2 failed");
          return {
            data: {
              attachments: [
                {
                  attachment_id: "att:p2",
                  subject_digest: "sha256:paged",
                  document_id: "doc:page-2",
                  attachment_status: "attached_verified",
                  artifact_kind: "sbom",
                  component_count: 0,
                },
              ],
              truncated: false,
            },
            error: null,
            truth,
          };
        }
        return {
          data: {
            attachments: [
              {
                attachment_id: "att:p1",
                subject_digest: "sha256:paged",
                document_id: "doc:page-1",
                attachment_status: "attached_verified",
                artifact_kind: "sbom",
                component_count: 0,
              },
            ],
            truncated: true,
            next_cursor: { after_attachment_id: "att:p1" },
          },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    renderInRouter(pagedClient);
    fireEvent.click(await screen.findByText("sha256:paged"));
    expect(await screen.findByText("doc:page-1")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Load more attachments" }));
    expect(await screen.findByText("page 2 failed")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("doc:page-2")).toBeInTheDocument();
    expect(screen.getByText("doc:page-1")).toBeInTheDocument();
  });

  it("wraps SBOM subjects table in a keyboard-focusable horizontal scroll region backed by sbomPage.css", async () => {
    const css = readFileSync(resolve(__dirname, "../sbomPage.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      const client = {
        get: async (path: string) => {
          const truth = {
            profile: "production",
            level: "exact" as const,
            capability: "sbom",
            freshness: { state: "fresh" as const },
          };
          if (path.includes("/attachments/count")) {
            return { data: { total_attachments: 1 }, error: null, truth };
          }
          return {
            data: {
              group_by: "subject_digest",
              truncated: false,
              buckets: [{ dimension: "subject_digest", value: "sha256:scroll1", count: 1 }],
            },
            error: null,
            truth,
          };
        },
      } as unknown as EshuApiClient;

      renderInRouter(client);
      await screen.findByText("sha256:scroll1");
      const region = screen.getByRole("region", { name: "SBOM subjects table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      style.remove();
    }
  });
});
