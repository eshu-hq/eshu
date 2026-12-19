import { render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { CapabilityMatrixPage } from "./CapabilityMatrixPage";
import { CollectorReadinessPage } from "./CollectorReadinessPage";
import { FreshnessCausalityPage } from "./FreshnessCausalityPage";
import { RepoSourcePage } from "./RepoSourcePage";
import { StatusPage } from "./StatusPage";
import { SurfaceInventoryPage } from "./SurfaceInventoryPage";
import type { EshuApiClient } from "../api/client";

describe("Wave 5 Platform Health, Catalog & Source Studios", () => {
  it("renders StatusPage studio header and honest em-dashes when unavailable", async () => {
    const client = {
      get: vi.fn().mockRejectedValue(new Error("offline")),
      getJson: vi.fn().mockRejectedValue(new Error("offline")),
    } as unknown as EshuApiClient;

    render(<StatusPage client={client} pollMs={0} />);

    expect(await screen.findByText("Status is unavailable from this source.")).toBeInTheDocument();
    expect(screen.getByText("PLATFORM · STATUS")).toBeInTheDocument();
    expect(screen.getByText("Offline")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Platform status posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
  });

  it("renders FreshnessCausalityPage studio header and honest offline Bento posture without fake dead-letter zeros", () => {
    render(<FreshnessCausalityPage />);

    expect(screen.getByText("PLATFORM · FRESHNESS")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Freshness causality posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
    expect(within(posture).queryByText(/0 dead-lettered/i)).not.toBeInTheDocument();
    expect(
      screen.queryByText(/GET \/api\/v0\/status\/freshness-causality/),
    ).not.toBeInTheDocument();
  });

  it("renders CollectorReadinessPage studio header and honest em-dashes when loading or unavailable", () => {
    const { rerender } = render(<CollectorReadinessPage provenance="loading" rows={[]} />);

    expect(screen.getByText("PLATFORM · COLLECTORS")).toBeInTheDocument();
    expect(screen.getByText("Loading")).toBeInTheDocument();
    expect(screen.queryByText("0 ready")).not.toBeInTheDocument();
    let posture = screen.getByRole("region", { name: "Collector readiness posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
    expect(within(posture).getAllByText("loading")).toHaveLength(4);

    rerender(<CollectorReadinessPage provenance="unavailable" rows={[]} />);

    expect(screen.getByText("Unavailable")).toBeInTheDocument();
    posture = screen.getByRole("region", { name: "Collector readiness posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
  });

  it("renders CapabilityMatrixPage studio header and honest em-dashes when disconnected", () => {
    render(<CapabilityMatrixPage />);

    expect(screen.getByText("CATALOG · CAPABILITIES")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Capability matrix posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
    expect(screen.queryByText(/GET \/api\/v0\/capabilities/)).not.toBeInTheDocument();
  });

  it("renders SurfaceInventoryPage studio header and honest em-dashes when disconnected", () => {
    render(<SurfaceInventoryPage />);

    expect(screen.getByText("CATALOG · SURFACES")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Surface inventory posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
    expect(screen.queryByText(/GET \/api\/v0\/surface-inventory/)).not.toBeInTheDocument();
  });

  it("renders RepoSourcePage studio header and honest disconnected Bento posture", () => {
    render(
      <MemoryRouter initialEntries={["/repositories/repository%3Ar_1/source?path=README.md"]}>
        <Routes>
          <Route path="/repositories/:id/source" element={<RepoSourcePage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByText("CODE · SOURCE")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Repository source posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
    expect(within(posture).getAllByText("disconnected")).toHaveLength(4);
    expect(within(posture).queryByText("Loading")).not.toBeInTheDocument();
    expect(posture.querySelectorAll(".studio-bento-dot.tone-neutral")).toHaveLength(4);
    expect(posture.querySelector(".studio-bento-dot.tone-crit")).toBeNull();
  });
});
