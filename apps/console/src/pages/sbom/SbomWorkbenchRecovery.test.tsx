import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { SbomPage } from "../SbomPage";

function renderInRouter(client: EshuApiClient, initialEntry = "/sbom") {
  return render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <SbomPage client={client} sourceLabel="demo" />
    </MemoryRouter>,
  );
}

describe("SBOM Workbench edge cases and pagination recovery", () => {
  it("keeps unknown subject_digest buckets non-clickable so they never issue an empty drilldown", async () => {
    const requestedPaths: string[] = [];
    const unknownClient = {
      get: async (path: string) => {
        requestedPaths.push(path);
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
              by_attachment_status: { unknown_subject: 2 },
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
              buckets: [
                { dimension: "subject_digest", value: "unknown", count: 2 },
                { dimension: "subject_digest", value: "sha256:valid1", count: 1 },
              ],
            },
            error: null,
            truth,
          };
        }
        return { data: { attachments: [], truncated: false }, error: null, truth };
      },
    } as unknown as EshuApiClient;

    renderInRouter(unknownClient);
    const unknownText = await screen.findByText("unknown");
    expect(screen.queryByRole("button", { name: "unknown" })).toBeNull();
    expect(screen.getByRole("button", { name: "sha256:valid1" })).toBeInTheDocument();

    fireEvent.click(unknownText);
    expect(requestedPaths.some((p) => p.includes("subject_digest=unknown"))).toBe(false);
    expect(
      screen.getByText("Select a subject digest to see its attachments and provenance."),
    ).toBeInTheDocument();
  });

  it("recovers Tab 2 Attachments Explorer from a failed Load more without discarding page 1", async () => {
    let page2Calls = 0;
    const pagedTab2Client = {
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
        if (path.includes("after_attachment_id=att%3At2-p1")) {
          page2Calls += 1;
          if (page2Calls === 1) throw new Error("tab2 page 2 timeout");
          return {
            data: {
              attachments: [
                {
                  attachment_id: "att:t2-p2",
                  subject_digest: "sha256:t2",
                  document_id: "doc:t2-p2",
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
                attachment_id: "att:t2-p1",
                subject_digest: "sha256:t2",
                document_id: "doc:t2-p1",
                attachment_status: "attached_verified",
                artifact_kind: "sbom",
                component_count: 0,
              },
            ],
            truncated: true,
            next_cursor: { after_attachment_id: "att:t2-p1" },
          },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    renderInRouter(pagedTab2Client, "/sbom?tab=attachments&repository_id=repository:demo&limit=1");
    expect((await screen.findAllByText("att:t2-p1")).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText("tab2 page 2 timeout")).toBeInTheDocument();
    expect(screen.getAllByText("att:t2-p1").length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("att:t2-p2")).toBeInTheDocument();
    expect(screen.getAllByText("att:t2-p1").length).toBeGreaterThan(0);
  });

  it("retries Tab 3 SBOM Components on the failing page cursor instead of jumping to page 1", async () => {
    let page2Calls = 0;
    const seenCursors: string[] = [];
    const pagedCompClient = {
      get: async (path: string) => {
        const truth = {
          profile: "production",
          level: "exact" as const,
          capability: "sbom",
          freshness: { state: "fresh" as const },
        };
        if (path.includes("/attachments/count")) {
          return {
            data: { total_attachments: 1, by_attachment_status: {}, by_artifact_kind: {} },
            error: null,
            truth,
          };
        }
        const url = new URL(path, "http://localhost");
        const cursor = url.searchParams.get("cursor") ?? "";
        seenCursors.push(cursor);
        if (cursor === "cur-p2") {
          page2Calls += 1;
          if (page2Calls === 1) throw new Error("comp page 2 failed");
          return {
            data: {
              components: [
                {
                  scope_id: "s1",
                  document_id: "d1",
                  component_key: "k2",
                  package_name: "pkg-two",
                  ecosystem: "npm",
                  version: "2.0.0",
                  observed_at: "2026-01-15T12:00:00Z",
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
            components: [
              {
                scope_id: "s1",
                document_id: "d1",
                component_key: "k1",
                package_name: "pkg-one",
                ecosystem: "npm",
                version: "1.0.0",
                observed_at: "2026-01-15T12:00:00Z",
              },
            ],
            truncated: true,
            next_cursor: "cur-p2",
          },
          error: null,
          truth,
        };
      },
    } as unknown as EshuApiClient;

    renderInRouter(pagedCompClient, "/sbom?tab=components&limit=1");
    expect(await screen.findByText("pkg-one@1.0.0")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(await screen.findByText("comp page 2 failed")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("pkg-two@2.0.0")).toBeInTheDocument();
    expect(seenCursors).toEqual(["", "cur-p2", "cur-p2"]);
  });
});
