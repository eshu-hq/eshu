import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import { CollectorHeartbeatTable, LiveActivityTable } from "./OperationsTables";
import type { OperationsBoard, OperationsCollectorRow } from "../../api/operationsBoard";

function collectorRow(overrides: Partial<OperationsCollectorRow> = {}): OperationsCollectorRow {
  return {
    instanceId: "aws-cloud-prod-core",
    kind: "aws",
    displayName: "AWS Cloud",
    mode: "claim_driven",
    health: "healthy",
    lastObservedAt: "2026-12-15T00:00:00Z",
    freshness: "fresh",
    ...overrides,
  };
}

describe("OperationsTables", () => {
  it("renders collector instance IDs alongside display names and filters heartbeats by freshness and text", () => {
    render(
      <CollectorHeartbeatTable
        rows={[
          collectorRow({ instanceId: "aws-cloud-prod-core", freshness: "fresh" }),
          collectorRow({
            instanceId: "aws-cloud-qa-core",
            health: "degraded",
            freshness: "stale",
          }),
        ]}
      />,
    );

    expect(screen.getByText("aws-cloud-prod-core")).toBeInTheDocument();
    expect(screen.getByText("aws-cloud-qa-core")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Stale (1)" }));
    expect(screen.getByText("aws-cloud-qa-core")).toBeInTheDocument();
    expect(screen.queryByText("aws-cloud-prod-core")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "All (2)" }));
    fireEvent.change(screen.getByLabelText("Filter collector heartbeats"), {
      target: { value: "prod-core" },
    });
    expect(screen.getByText("aws-cloud-prod-core")).toBeInTheDocument();
    expect(screen.queryByText("aws-cloud-qa-core")).not.toBeInTheDocument();
  });

  it("caps long activity lists at 20 rows by default with a Show all toggle", () => {
    const liveActivity = Array.from({ length: 24 }, (_, idx) => ({
      workItemId: `wi-${idx}`,
      stage: "reducer",
      status: "running",
      domain: `domain-${idx}`,
      leaseOwner: "worker-1",
      claimUntil: null,
      attemptCount: 1,
      updatedAt: null,
      createdAt: null,
      ageSeconds: 10,
      scopeKind: "repository",
      collectorKind: "git",
      sourceSystem: "github",
      sourceKey: `repository:r_${idx}`,
      sourceDisplay: `acme/service-${idx}`,
      generationState: "active" as const,
    }));
    const board: OperationsBoard = {
      asOf: "2026-12-15T00:00:00Z",
      scoped: false,
      health: { state: "healthy", reasons: [] },
      collectors: [],
      stageSummaries: [],
      queue: {
        outstanding: 24,
        inFlight: 24,
        retrying: 0,
        succeeded: 0,
        deadLetter: 0,
        failed: 0,
        overdueClaims: 0,
      },
      domainBacklogs: [],
      liveActivity,
      truncated: false,
      limit: 100,
      provenance: "live",
    };

    render(<LiveActivityTable board={board} />, { wrapper: MemoryRouter });

    expect(screen.getByText("acme/service-0")).toBeInTheDocument();
    expect(screen.queryByText("acme/service-23")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Show all (24)" }));
    expect(screen.getByText("acme/service-23")).toBeInTheDocument();
  });
});
