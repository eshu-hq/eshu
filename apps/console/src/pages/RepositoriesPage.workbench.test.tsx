// Repository Directory proofs for the /repositories workbench (#12804), per the
// arbiter ruling: the Directory is catalog-backed and client-windowed.
//   (a) a 120-repo catalog windows 50/50/20, a filter change resets to page 1,
//       and every count stays on the full filtered set;
//   (b) without the boot catalog the fallback read keeps the truncation banner;
//   (c) a fast selection switch never shows the previous repository's detail;
//   (e) a ready boot catalog means zero /api/v0/repositories requests;
// plus: inactive workbench tabs issue zero requests.
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import { RepositoriesPage } from "./RepositoriesPage";
import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";
import { demoModel } from "../console/demoModel";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import { repositoryWorkbenchClient } from "../test/repositoryWorkbenchClient";

const PAGER = "Repository directory pagination";

function repo(index: number): RepoListItem {
  return {
    id: `repository:repo-${index}`,
    name: `repo-${index}`,
    repoSlug: `sample/repo-${index}`,
    remoteUrl: "",
    isDependency: index % 6 === 0,
    groupKey: "sample",
    groupSource: "repo_slug_namespace",
    groupTruth: "derived",
    groupKind: "source",
    groupReason: "synthetic fixture",
  };
}

function readyCatalog(count: number): RepositoryCatalogState {
  return {
    kind: "ready",
    completeness: "complete",
    repositories: Array.from({ length: count }, (_, i) => repo(i + 1)),
    warning: "",
  };
}

function recordingClient(): { client: EshuApiClient; calls: string[] } {
  const calls: string[] = [];
  const client = {
    get: async (path: string) => {
      calls.push(path);
      return { data: {}, error: null, truth: null };
    },
  } as unknown as EshuApiClient;
  return { client, calls };
}

function tableRows(container: HTMLElement): number {
  return container.querySelectorAll(".repo-table tbody tr").length;
}

function pagerButton(name: "Previous" | "Next"): HTMLElement {
  return within(screen.getByLabelText(PAGER)).getByRole("button", { name });
}

describe("Repository Directory (catalog-backed, client-windowed)", () => {
  it("windows 120 repositories 50/50/20 and keeps counts on the full set", async () => {
    const { client, calls } = recordingClient();
    const { container } = render(
      <RepositoriesPage client={client} model={demoModel} repositoryCatalog={readyCatalog(120)} />,
      { wrapper: MemoryRouter },
    );
    expect(await screen.findByText("120 repositories")).toBeInTheDocument();
    expect(screen.getByText("live · catalog-backed, client-windowed")).toBeInTheDocument();
    expect(tableRows(container)).toBe(50);
    expect(screen.getByText("Rows 1–50 of 120")).toBeInTheDocument();
    expect(pagerButton("Previous")).toBeDisabled();

    fireEvent.click(pagerButton("Next"));
    expect(tableRows(container)).toBe(50);
    expect(screen.getByText("Rows 51–100 of 120")).toBeInTheDocument();
    fireEvent.click(pagerButton("Next"));
    expect(tableRows(container)).toBe(20);
    expect(screen.getByText("Rows 101–120 of 120")).toBeInTheDocument();
    expect(pagerButton("Next")).toBeDisabled();
    // Counts describe the whole inventory, not the visible window.
    expect(screen.getByText("120 repositories")).toBeInTheDocument();
    const kinds = screen.getByRole("group", { name: "Repository kind" });
    expect(within(kinds).getByRole("button", { name: /^All/ })).toHaveTextContent("120");
    expect(within(kinds).getByRole("button", { name: /^Dependencies/ })).toHaveTextContent("20");

    // A filter change returns to the first window.
    fireEvent.change(screen.getByLabelText("Find a repository or group"), {
      target: { value: "repo" },
    });
    expect(screen.getByText("Rows 1–50 of 120")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Find a repository or group"), {
      target: { value: "repo-1" },
    });
    expect(screen.getByText("32 repositories")).toBeInTheDocument();
    expect(tableRows(container)).toBe(32);
    expect(screen.queryByLabelText(PAGER)).not.toBeInTheDocument();

    // (e) The ready boot catalog is the only source: zero repository reads.
    expect(calls).toEqual([]);
  });

  it("keeps the truncation banner when it falls back to its own catalog read", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    const calls: string[] = [];
    const client = {
      get: async (path: string) => {
        calls.push(path);
        const offset = Number(new URL(path, "https://e.test").searchParams.get("offset") ?? "0");
        const repositories =
          offset === 0
            ? [
                {
                  id: "repository:only",
                  name: "only",
                  repo_slug: "sample/only",
                  is_dependency: false,
                },
              ]
            : [];
        return { data: { repositories, truncated: true, offset }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;
    render(<RepositoriesPage client={client} model={demoModel} />, { wrapper: MemoryRouter });

    expect(await screen.findByText(/Repository inventory is incomplete:/)).toBeInTheDocument();
    expect(screen.getByText("1 repositories")).toBeInTheDocument();
    expect(calls.every((path) => path.startsWith("/api/v0/repositories?"))).toBe(true);
    warn.mockRestore();
  });

  it("never shows the previous repository's detail after a fast selection switch", async () => {
    const pending = new Map<string, (value: unknown) => void>();
    const client = {
      get: (path: string) => {
        const match = /repositories\/([^/]+)\/stats/.exec(path);
        if (!match) return Promise.resolve({ data: {}, error: null, truth: null });
        const id = decodeURIComponent(match[1] ?? "");
        return new Promise((resolve) => pending.set(id, resolve));
      },
    } as unknown as EshuApiClient;
    const { container } = render(
      <RepositoriesPage client={client} model={demoModel} repositoryCatalog={readyCatalog(3)} />,
      { wrapper: MemoryRouter },
    );
    await screen.findByText("3 repositories");
    const rowFor = (name: string): HTMLElement => {
      const cell = within(container.querySelector(".repo-table") as HTMLElement).getByText(name);
      return cell.closest("tr") as HTMLElement;
    };
    const stats = (id: string, files: number) => ({
      data: { repository: { id, name: id }, file_count: files, entity_count: files },
      error: null,
      truth: null,
    });

    fireEvent.click(rowFor("repo-1"));
    await waitFor(() => expect(pending.has("repository:repo-1")).toBe(true));
    fireEvent.click(rowFor("repo-2"));
    await waitFor(() => expect(pending.has("repository:repo-2")).toBe(true));

    // The first selection answers late: it must never render.
    await act(async () => pending.get("repository:repo-1")?.(stats("repository:repo-1", 111)));
    expect(screen.queryByText("111")).not.toBeInTheDocument();
    expect(screen.getByText("Loading detail…")).toBeInTheDocument();

    await act(async () => pending.get("repository:repo-2")?.(stats("repository:repo-2", 222)));
    expect(await screen.findAllByText("222")).not.toHaveLength(0);
    expect(screen.queryByText("111")).not.toBeInTheDocument();
  });

  it("wraps the repository directory table in a keyboard-focusable horizontal scroll region with real CSS overflow", async () => {
    const css = readFileSync(resolve(__dirname, "./repositories.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      const { client } = recordingClient();
      render(
        <RepositoriesPage client={client} model={demoModel} repositoryCatalog={readyCatalog(6)} />,
        { wrapper: MemoryRouter },
      );
      expect(await screen.findByText("6 repositories")).toBeInTheDocument();
      const region = screen.getByRole("region", { name: "Repository directory table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      style.remove();
    }
  });
});

describe("Repositories workbench tabs", () => {
  it("issues zero requests for tabs that are not active", async () => {
    const fake = repositoryWorkbenchClient({ pageCap: 10 });
    render(
      <MemoryRouter initialEntries={["/repositories"]}>
        <RepositoriesPage
          client={fake.client}
          model={demoModel}
          repositoryCatalog={readyCatalog(5)}
        />
      </MemoryRouter>,
    );
    await screen.findByText("5 repositories");
    expect(fake.calls).toEqual([]);

    fireEvent.click(screen.getByRole("tab", { name: "Language Inventory" }));
    expect(await screen.findByTestId("repositories-languages-tab")).toBeInTheDocument();
    await waitFor(() => expect(fake.calls.length).toBeGreaterThan(0));
    expect(fake.calls.every((url) => url.includes("/language-inventory"))).toBe(true);

    const beforeManifests = fake.calls.length;
    fireEvent.click(screen.getByRole("tab", { name: "Manifest Dependencies" }));
    expect(await screen.findByTestId("repositories-manifests-tab")).toBeInTheDocument();
    expect(screen.queryByTestId("repositories-languages-tab")).not.toBeInTheDocument();
    // Manifests waits for a repository: opening the tab reads nothing.
    expect(fake.calls).toHaveLength(beforeManifests);

    fireEvent.click(screen.getByRole("tab", { name: "Repository Directory" }));
    expect(await screen.findByText("5 repositories")).toBeInTheDocument();
    expect(fake.calls).toHaveLength(beforeManifests);
    expect(fake.calls.some((url) => url.startsWith("/api/v0/repositories?"))).toBe(false);
  });

  it("opens straight on a deep-linked tab without reading the directory", async () => {
    const fake = repositoryWorkbenchClient({ pageCap: 10 });
    render(
      <MemoryRouter initialEntries={["/repositories?tab=languages"]}>
        <RepositoriesPage client={fake.client} model={demoModel} />
      </MemoryRouter>,
    );
    expect(await screen.findByTestId("repositories-languages-tab")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Language Inventory" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await waitFor(() => expect(fake.calls.length).toBeGreaterThan(0));
    expect(fake.calls.every((url) => url.includes("/language-inventory"))).toBe(true);
  });
});
