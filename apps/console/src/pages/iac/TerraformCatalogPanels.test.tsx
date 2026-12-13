import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import TerraformModulesPanel from "./TerraformModulesPanel";
import TerraformProvidersPanel from "./TerraformProvidersPanel";
import type { EshuApiClient } from "../../api/client";
import { EshuApiHttpError } from "../../api/client";
import { createDemoApiClient } from "../../api/demoClient";

function renderPanel(panel: React.ReactElement) {
  return render(<MemoryRouter>{panel}</MemoryRouter>);
}

function spyClient() {
  const demo = createDemoApiClient();
  const get = vi.fn((path: string, options?: { readonly signal?: AbortSignal }) =>
    demo.get(path, options),
  );
  return { client: { get } as unknown as EshuApiClient, get };
}

describe("TerraformProvidersPanel", () => {
  it("lists declarations with source links and leaves state bindings unlinked", async () => {
    const { client } = spyClient();
    renderPanel(<TerraformProvidersPanel client={client} />);

    expect(
      await screen.findByRole("link", {
        name: "repository:checkout-service .terraform.lock.hcl:3",
      }),
    ).toHaveAttribute(
      "href",
      "/repositories/repository%3Acheckout-service/source?path=.terraform.lock.hcl&lineStart=3",
    );
    expect(screen.getByText("State binding")).toBeInTheDocument();
    expect(screen.getByText("aws · alias replica")).toBeInTheDocument();
  });

  it("sends exactly one comparison bound and shows the exclusion banner", async () => {
    const { client, get } = spyClient();
    renderPanel(<TerraformProvidersPanel client={client} />);
    await screen.findByText("State binding");

    fireEvent.change(screen.getByLabelText("Version skew comparison"), {
      target: { value: "version_below" },
    });
    fireEvent.change(screen.getByLabelText("Provider version bound"), {
      target: { value: "5" },
    });
    fireEvent.change(screen.getByLabelText("Version skew comparison"), {
      target: { value: "major_below" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    const banner = await screen.findByRole("note", { name: "Partial comparison" });
    const path = get.mock.calls[get.mock.calls.length - 1]?.[0] ?? "";
    expect(path).toContain("major_below=5");
    expect(path).not.toContain("version_below");
    expect(within(banner).getByText("range · 2")).toBeInTheDocument();
    expect(within(banner).getByText("unresolved · 1")).toBeInTheDocument();
    expect(
      within(banner).getByText("terraform_provider_unresolved_specs_excluded"),
    ).toBeInTheDocument();
  });

  it("rejects a malformed bound inline without sending a request", async () => {
    const { client, get } = spyClient();
    renderPanel(<TerraformProvidersPanel client={client} />);
    await screen.findByText("State binding");
    const before = get.mock.calls.length;

    fireEvent.change(screen.getByLabelText("Version skew comparison"), {
      target: { value: "version_below" },
    });
    fireEvent.change(screen.getByLabelText("Provider version bound"), {
      target: { value: "5.x" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    expect(screen.getByRole("alert")).toHaveTextContent("Version bound must be digits");
    expect(get.mock.calls.length).toBe(before);
  });

  it("renders the grouped rollup table", async () => {
    const { client } = spyClient();
    renderPanel(<TerraformProvidersPanel client={client} />);
    await screen.findByText("State binding");

    fireEvent.change(screen.getByLabelText("Group providers by"), {
      target: { value: "provider_source" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    const aws = await screen.findByText("registry.terraform.io/hashicorp/aws");
    const row = aws.closest("tr");
    expect(row).not.toBeNull();
    if (row === null) return;
    expect(within(row).getByText("4.67.0 – 5.42.0")).toBeInTheDocument();
    expect(screen.getByText("Provider source")).toBeInTheDocument();
  });

  it("shows an inline banner when the catalog is unsupported", async () => {
    const get = vi.fn(async () => {
      throw new EshuApiHttpError(501, {
        code: "unsupported_capability",
        message: "terraform provider catalog requires reducer-projected declarations",
        profiles: { current: "local_lightweight", required: "local_authoritative" },
      });
    });
    renderPanel(<TerraformProvidersPanel client={{ get } as unknown as EshuApiClient} />);

    const banner = await screen.findByText(/The Terraform provider catalog is unavailable/);
    expect(banner).toHaveTextContent("requires reducer-projected declarations");
    expect(screen.getByText(/unsupported_capability · requires local_authoritative/)).toBeVisible();
    expect(screen.queryByText(/Failed to load/)).not.toBeInTheDocument();
  });

  it("asks for an API connection when there is no client", () => {
    renderPanel(<TerraformProvidersPanel client={undefined} />);
    expect(
      screen.getByText("Connect an Eshu API to browse the Terraform provider catalog."),
    ).toBeInTheDocument();
  });
});

describe("TerraformModulesPanel", () => {
  it("lists modules with consumers, resolved internal repos, and blast-radius pivots", async () => {
    const { client } = spyClient();
    renderPanel(<TerraformModulesPanel client={client} />);

    const pivots = await screen.findAllByRole("link", { name: "Blast radius for module network" });
    expect(pivots[0]).toHaveAttribute(
      "href",
      "/impact?kind=terraform_module&target=git%3A%3Ahttps%3A%2F%2Fgit.example.test%2Fplatform%2Fterraform-modules%2F%2Fnetwork%3Fref%3Dv2.3.0",
    );
    expect(screen.getAllByRole("link", { name: "repository:platform-modules" })[0]).toHaveAttribute(
      "href",
      "/repositories/repository%3Aplatform-modules/source",
    );
  });

  it("filters by version bound and groups by source", async () => {
    const { client, get } = spyClient();
    renderPanel(<TerraformModulesPanel client={client} />);
    await screen.findAllByRole("link", { name: "Blast radius for module network" });

    fireEvent.change(screen.getByLabelText("Module version bound"), { target: { value: "5" } });
    fireEvent.change(screen.getByLabelText("Group modules by"), { target: { value: "source" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await screen.findByRole("note", { name: "Partial comparison" });
    expect(get.mock.calls[get.mock.calls.length - 1]?.[0]).toBe(
      "/api/v0/terraform/modules?version_below=5&group_by=source&limit=50",
    );
    expect(screen.getByRole("columnheader", { name: "Declarations" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Blast radius for module/ })).toBeNull();
  });
});
