import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import DeployableUnitPacketPanel from "./DeployableUnitPacketPanel";
import type { PacketQuery } from "./impactQueryState";
import type { EshuApiClient } from "../../api/client";

const query: PacketQuery = { generationId: "gen-1", repositoryId: "", scopeId: "scope-a" };

function packetEnvelope(packetId: string): Record<string, unknown> {
  return {
    data: { packet_id: packetId, schema: "investigation_evidence_packet.v2" },
    error: null,
    truth: {
      basis: "semantic_facts",
      capability: "admission_decisions.list",
      freshness: { state: "fresh" },
      level: "exact",
      profile: "local_authoritative",
    },
  };
}

describe("DeployableUnitPacketPanel", () => {
  it("loads the URL-owned packet and never updates after unmount", async () => {
    let resolve!: (value: unknown) => void;
    const get = vi.fn(
      () =>
        new Promise((resolvePromise) => {
          resolve = resolvePromise;
        }),
    );
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => undefined);
    const view = render(
      <DeployableUnitPacketPanel
        canLoad
        client={{ get } as unknown as EshuApiClient}
        onSubmit={() => undefined}
        query={query}
      />,
    );

    expect(await screen.findByRole("status")).toHaveTextContent("Loading packet...");
    expect(get).toHaveBeenCalledWith(
      "/api/v0/investigations/deployable-unit/packet?scope_id=scope-a&generation_id=gen-1&max_source_facts=50",
    );
    view.unmount();
    resolve(packetEnvelope("packet:late"));
    await new Promise((settle) => setTimeout(settle, 0));
    expect(consoleError).not.toHaveBeenCalled();
    consoleError.mockRestore();
  });

  it("refetches on an explicit resubmit of unchanged inputs and reports the URL query", async () => {
    const get = vi.fn(async () => packetEnvelope("packet:a"));
    const onSubmit = vi.fn();
    render(
      <DeployableUnitPacketPanel
        canLoad
        client={{ get } as unknown as EshuApiClient}
        onSubmit={onSubmit}
        query={query}
      />,
    );

    expect(await screen.findByText("packet:a")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Load deployable-unit packet" }));
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
    expect(onSubmit).toHaveBeenCalledWith(query);
  });

  it("requires scope_id and generation_id before submitting", () => {
    const onSubmit = vi.fn();
    render(
      <DeployableUnitPacketPanel
        canLoad
        client={{ get: vi.fn() } as unknown as EshuApiClient}
        onSubmit={onSubmit}
        query={{ generationId: "", repositoryId: "", scopeId: "" }}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Load deployable-unit packet" }));
    expect(screen.getByText("scope_id and generation_id are required.")).toBeInTheDocument();
    expect(onSubmit).not.toHaveBeenCalled();
  });
});
