import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { demoModel } from "../../console/demoModel";
import { IacPage } from "../IacPage";
import {
  authoritativeIacEnvelope,
  BackButton,
  iacEnvelope,
  iacRow,
  LocationProbe,
  renderIacPage,
} from "../iacPageTestSupport";

const emptyModel = { ...demoModel, iacResources: [] };

function moduleRow(id: string, name: string) {
  return {
    id,
    kind: "module",
    name,
    repo_id: "repository:r1",
    relative_path: "network.tf",
    line_number: 4,
    source: "registry.example.test/sample/vpc/aws",
    version: "5.1.2",
  };
}

describe("IaC workbench tabs", () => {
  it("keeps the default tab out of the URL and switches views by keyboard", async () => {
    const get = vi.fn(() => new Promise(() => undefined));
    const client = { get } as unknown as EshuApiClient;
    renderIacPage(
      <>
        <IacPage client={client} model={emptyModel} />
        <LocationProbe />
      </>,
    );

    const resources = screen.getByRole("tab", { name: "Resources" });
    expect(resources).toHaveAttribute("aria-selected", "true");
    expect(resources).toHaveAttribute("aria-controls", "iac-panel-resources");
    expect(screen.getByRole("tab", { name: "Provider catalog" })).not.toHaveAttribute(
      "aria-controls",
    );
    expect(screen.getByRole("tab", { name: "Module catalog" })).toHaveAttribute("tabindex", "-1");
    expect(screen.getByTestId("iac-location")).toHaveTextContent(/^\/iac$/);

    fireEvent.keyDown(resources, { key: "ArrowRight" });
    await waitFor(() =>
      expect(screen.getByTestId("iac-location")).toHaveTextContent("/iac?tab=providers"),
    );
    expect(screen.getByRole("tab", { name: "Provider catalog" })).toHaveFocus();

    fireEvent.keyDown(screen.getByRole("tab", { name: "Provider catalog" }), { key: "End" });
    await waitFor(() =>
      expect(screen.getByTestId("iac-location")).toHaveTextContent("/iac?tab=modules"),
    );
    fireEvent.keyDown(screen.getByRole("tab", { name: "Module catalog" }), { key: "Home" });
    await waitFor(() => expect(screen.getByTestId("iac-location")).toHaveTextContent(/^\/iac$/));
  });

  it("does not call the inventory API while a catalog tab is open", async () => {
    const get = vi.fn((_path: string) => new Promise(() => undefined));
    const client = { get } as unknown as EshuApiClient;
    renderIacPage(<IacPage client={client} model={emptyModel} />, ["/iac?tab=providers"]);

    expect(await screen.findByLabelText("Filter by provider source")).toBeInTheDocument();
    await waitFor(() => expect(get).toHaveBeenCalledTimes(1));
    expect(get.mock.calls[0]?.[0]).toBe("/api/v0/terraform/providers?limit=50");
  });
});

describe("IaC resources kinds and inspector", () => {
  it("offers all five kinds and applies a kind chip with authoritative counts", async () => {
    const get = vi
      .fn()
      .mockResolvedValue(authoritativeIacEnvelope([iacRow("r1", "aws_s3_bucket.logs")]));
    const client = { get } as unknown as EshuApiClient;
    renderIacPage(<IacPage client={client} model={emptyModel} />);

    await waitFor(() => expect(screen.getByText("aws_s3_bucket.logs")).toBeInTheDocument());
    const kinds = within(screen.getByLabelText("Filter by kind")).getAllByRole("option");
    expect(kinds.map((option) => option.getAttribute("value"))).toEqual([
      "resource",
      "module",
      "data-source",
      "state-resource",
      "backend",
    ]);
    const chips = within(screen.getByRole("group", { name: "IaC kinds" }));
    expect(chips.getByRole("button", { name: "Modules · 612" })).toBeInTheDocument();
    // A config-only summary has no backend count; the chip must not invent one.
    expect(chips.getByRole("button", { name: "Backends" })).toBeInTheDocument();

    fireEvent.click(chips.getByRole("button", { name: "State resources" }));
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
    expect(get.mock.calls[1]?.[0]).toContain("kind=state-resource");
  });

  it("shows module source and version and gates the inspector pivots on evidence", async () => {
    const get = vi.fn().mockResolvedValue({
      ...iacEnvelope([moduleRow("m1", "vpc")]),
      data: { ...iacEnvelope([moduleRow("m1", "vpc")]).data, kind: "module" },
    });
    const client = { get } as unknown as EshuApiClient;
    renderIacPage(<IacPage client={client} model={emptyModel} />, ["/iac?kind=module"]);

    await waitFor(() => expect(screen.getByRole("button", { name: "vpc" })).toBeInTheDocument());
    expect(screen.getByRole("columnheader", { name: "Source" })).toBeInTheDocument();
    expect(screen.getByText("registry.example.test/sample/vpc/aws")).toBeInTheDocument();
    expect(screen.getByText("5.1.2")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "vpc" }));
    const inspector = within(screen.getByRole("dialog", { name: "vpc" }));
    expect(inspector.getByRole("link", { name: "Investigate blast radius" })).toHaveAttribute(
      "href",
      "/impact?kind=terraform_module&target=vpc&repoId=repository%3Ar1",
    );
    expect(inspector.getByRole("link", { name: "Repository source" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar1/source",
    );
    expect(inspector.getByRole("link", { name: "Cloud & IaC drift" })).toHaveAttribute(
      "href",
      "/cloud-drift",
    );

    fireEvent.keyDown(screen.getByRole("dialog", { name: "vpc" }), { key: "Escape" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("omits the blast-radius and repository pivots without module or repo evidence", async () => {
    const bare = { ...iacRow("r9", "aws_kms_key.main"), module: "", repo_id: "" };
    const get = vi.fn().mockResolvedValue(iacEnvelope([bare]));
    const client = { get } as unknown as EshuApiClient;
    renderIacPage(<IacPage client={client} model={emptyModel} />);

    fireEvent.click(await screen.findByRole("button", { name: "aws_kms_key.main" }));
    const inspector = within(screen.getByRole("dialog", { name: "aws_kms_key.main" }));
    expect(inspector.queryByRole("link", { name: "Investigate blast radius" })).toBeNull();
    expect(inspector.queryByRole("link", { name: "Repository source" })).toBeNull();
    expect(inspector.getByRole("link", { name: "Open in Graph Explorer" })).toBeInTheDocument();
  });

  it("re-reads the same view when Apply is pressed without changes", async () => {
    const get = vi.fn().mockResolvedValue(iacEnvelope([iacRow("r1", "aws_s3_bucket.logs")]));
    const client = { get } as unknown as EshuApiClient;
    renderIacPage(<IacPage client={client} model={emptyModel} />, ["/iac?kind=resource"]);

    await waitFor(() => expect(screen.getByText("aws_s3_bucket.logs")).toBeInTheDocument());
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
    expect(get.mock.calls[1]?.[0]).toBe(get.mock.calls[0]?.[0]);
  });

  it("does not revive a live page after switching to demo and back", async () => {
    const get = vi
      .fn()
      .mockResolvedValueOnce(iacEnvelope([iacRow("live-1", "aws_s3_bucket.private-live")]))
      .mockImplementationOnce(() => new Promise(() => undefined));
    const client = { get } as unknown as EshuApiClient;
    const rendered = renderIacPage(<IacPage client={client} model={emptyModel} />);
    await waitFor(() => expect(screen.getByText("aws_s3_bucket.private-live")).toBeInTheDocument());

    rendered.rerender(
      <MemoryRouter>
        <IacPage client={client} sourceLabel="demo fixtures" model={demoModel} />
      </MemoryRouter>,
    );
    rendered.rerender(
      <MemoryRouter>
        <IacPage client={client} model={emptyModel} />
      </MemoryRouter>,
    );

    expect(screen.queryByText("aws_s3_bucket.private-live")).not.toBeInTheDocument();
    expect(screen.getByText("Loading current IaC inventory…")).toBeInTheDocument();
  });

  it("does not reopen the inspector or steal focus after a row is filtered out and returns", () => {
    renderIacPage(<IacPage model={demoModel} />);

    fireEvent.click(screen.getByRole("button", { name: "aws_s3_bucket.assets" }));
    expect(screen.getByRole("dialog", { name: "aws_s3_bucket.assets" })).toBeInTheDocument();

    const search = screen.getByLabelText("Search IaC resources");
    search.focus();
    fireEvent.change(search, { target: { value: "iam" } });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    fireEvent.change(search, { target: { value: "" } });
    expect(screen.getByRole("button", { name: "aws_s3_bucket.assets" })).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(search).toHaveFocus();
  });

  it("does not reopen the inspector after paging to Next and returning via Previous", async () => {
    const page1 = iacEnvelope([iacRow("r1", "aws_s3_bucket.logs")], {
      afterId: "r1",
      afterName: "aws_s3_bucket.logs",
      truncated: true,
    });
    const page2 = iacEnvelope([iacRow("r2", "aws_s3_bucket.archive")]);
    const get = vi
      .fn()
      .mockResolvedValueOnce(page1)
      .mockResolvedValueOnce(page2)
      .mockResolvedValueOnce(page1);
    const client = { get } as unknown as EshuApiClient;
    renderIacPage(<IacPage client={client} model={emptyModel} />);

    fireEvent.click(await screen.findByRole("button", { name: "aws_s3_bucket.logs" }));
    expect(screen.getByRole("dialog", { name: "aws_s3_bucket.logs" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    await waitFor(() => expect(screen.getByText("aws_s3_bucket.archive")).toBeInTheDocument());
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "aws_s3_bucket.logs" })).toBeInTheDocument(),
    );
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("formats large resource type and module summary selector counts with compact fmt notation", async () => {
    const types = Array.from({ length: 1200 }, (_, i) => ({
      count: 1,
      kind: "resource",
      value: `aws_type_${i}`,
    }));
    const modules = Array.from({ length: 1500 }, (_, i) => ({
      count: 1,
      value: `mod_${i}`,
    }));
    const base = authoritativeIacEnvelope([]);
    const get = vi.fn(async () => ({
      ...base,
      data: {
        ...base.data,
        summary: {
          ...base.data.summary,
          modules,
          truncated: { types: true },
          types,
        },
      },
    }));
    renderIacPage(<IacPage client={{ get } as unknown as EshuApiClient} model={emptyModel} />);

    expect(await screen.findByText("1.2k+")).toBeInTheDocument();
    expect(screen.getByText("1.5k")).toBeInTheDocument();
  });

  it("renders em-dash posture on live error and resolves human repository selection in the filter picker", async () => {
    const requestedPaths: string[] = [];
    const failingGet = vi.fn(async () => {
      throw new Error("HTTP 503");
    });
    const { unmount } = renderIacPage(
      <IacPage client={{ get: failingGet } as unknown as EshuApiClient} model={emptyModel} />,
    );
    expect(await screen.findByText(/Failed to load IaC resources: HTTP 503/)).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "IaC inventory posture" });
    for (const label of ["Resources (current)", "Rows on this page", "Resource types", "Modules"]) {
      const tile = within(posture).getByText(label).closest(".studio-bento-tile");
      expect(tile).toHaveTextContent("—");
      expect(tile).toHaveTextContent("API not available");
    }
    unmount();

    const get = vi.fn(async (path: string) => {
      requestedPaths.push(path);
      return authoritativeIacEnvelope([]);
    });
    renderIacPage(
      <IacPage
        client={{ get } as unknown as EshuApiClient}
        model={emptyModel}
        repositories={[
          {
            groupKey: "infra",
            groupKind: "platform",
            groupReason: "fixture",
            groupSource: "repo_slug_namespace",
            groupTruth: "derived",
            id: "repository:r_infra",
            isDependency: false,
            name: "infra-eks",
            remoteUrl: "",
            repoSlug: "acme/infra-eks",
          },
        ]}
      />,
    );

    await screen.findByRole("region", { name: "IaC inventory posture" });
    const repoPicker = screen.getByRole("combobox", { name: "Filter by repository" });
    fireEvent.focus(repoPicker);
    fireEvent.mouseDown(await screen.findByRole("option", { name: /infra-eks/i }));
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() =>
      expect(requestedPaths.some((p) => p.includes("repository=repository%3Ar_infra"))).toBe(true),
    );
  });

  it("discards uncommitted repository picker query after browser history navigation", async () => {
    const requestedPaths: string[] = [];
    const get = vi.fn(async (path: string) => {
      requestedPaths.push(path);
      return authoritativeIacEnvelope([iacRow("r1", "aws_s3_bucket.logs")]);
    });

    renderIacPage(
      <>
        <IacPage client={{ get } as unknown as EshuApiClient} model={emptyModel} />
        <LocationProbe />
        <BackButton />
      </>,
      ["/iac?repository=repository%3Ar_prev", "/iac?repository=repository%3Ar_curr"],
      1,
    );

    await waitFor(() => expect(get).toHaveBeenCalledTimes(1));
    const repoPicker = screen.getByRole("combobox", { name: "Filter by repository" });
    fireEvent.focus(repoPicker);
    fireEvent.change(repoPicker, { target: { value: "stale-uncommitted-repo" } });

    // Navigate back without blurring or submitting the uncommitted text.
    fireEvent.click(screen.getByRole("button", { name: "Browser back" }));
    await waitFor(() =>
      expect(screen.getByTestId("iac-location")).toHaveTextContent(
        "/iac?repository=repository%3Ar_prev",
      ),
    );
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));

    // Submitting Apply must keep the synced URL repository, never the stale query text.
    fireEvent.change(screen.getByLabelText("Search IaC resources"), {
      target: { value: "logs" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() => expect(get).toHaveBeenCalledTimes(3));
    const appliedUrl = screen.getByTestId("iac-location").textContent ?? "";
    expect(appliedUrl).toContain("repository=repository%3Ar_prev");
    expect(appliedUrl).not.toContain("stale-uncommitted-repo");
    expect(requestedPaths[2]).toContain("repository=repository%3Ar_prev");
    expect(requestedPaths[2]).not.toContain("stale-uncommitted-repo");
  });
});
