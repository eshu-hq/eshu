// Server-paging proofs for the /repositories workbench (#12804), one per
// paging style the Go contracts use: offset (language inventory), keyset pair
// (manifest dependencies), and opaque cursor (deployed infrastructure). Each
// proves 2-hop Next/Previous on the exact request tokens, stale rows cleared on
// a failed page, Retry re-reading the same token, and Next disabled from the
// server's explicit last-page signal.
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import type { EshuApiClient } from "../api/client";
import { RepositoryDeployedInfraSection } from "./repositories/RepositoryDeployedInfraSection";
import { RepositoryLanguagesTab } from "./repositories/RepositoryLanguagesTab";
import { RepositoryManifestSection } from "./repositories/RepositoryManifestSection";
import { repositoryWorkbenchClient } from "../test/repositoryWorkbenchClient";

const REPO = "repository:checkout-service";

function param(url: string, key: string): string | null {
  return new URL(url, "https://eshu.example.test").searchParams.get(key);
}

function callsTo(calls: readonly string[], fragment: string): string[] {
  return calls.filter((url) => url.includes(fragment));
}

function pager(label: string): HTMLElement {
  return screen.getByLabelText(label);
}

function pagerButton(label: string, name: "Previous" | "Next"): HTMLElement {
  return within(pager(label)).getByRole("button", { name });
}

async function clickWhenEnabled(label: string, name: "Previous" | "Next"): Promise<void> {
  await waitFor(() => expect(pagerButton(label, name)).toBeEnabled());
  fireEvent.click(pagerButton(label, name));
}

function rowNames(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll("tbody td.t-name")).map(
    (cell) => cell.textContent?.trim() ?? "",
  );
}

describe("Language inventory offset paging", () => {
  const LABEL = "Language inventory pagination";

  it("walks two hops forward and back on the exact offsets", async () => {
    const fake = repositoryWorkbenchClient({ pageCap: 10 });
    const { container } = render(<RepositoryLanguagesTab client={fake.client} />, {
      wrapper: MemoryRouter,
    });
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));
    const firstPage = rowNames(container);

    await clickWhenEnabled(LABEL, "Next");
    await clickWhenEnabled(LABEL, "Next");
    await waitFor(() => expect(screen.getByText("Offset 20")).toBeInTheDocument());
    await clickWhenEnabled(LABEL, "Previous");
    await clickWhenEnabled(LABEL, "Previous");
    await waitFor(() => expect(screen.getByText("Offset 0")).toBeInTheDocument());
    await waitFor(() => expect(rowNames(container)).toEqual(firstPage));

    const offsets = callsTo(fake.calls, "/language-inventory").map((url) => param(url, "offset"));
    expect(offsets).toEqual(["0", "10", "20", "10", "0"]);
  });

  it("disables Next from the server's last-page signal", async () => {
    const fake = repositoryWorkbenchClient({ pageCap: 10 });
    const { container } = render(<RepositoryLanguagesTab client={fake.client} />, {
      wrapper: MemoryRouter,
    });
    for (const offset of [10, 20, 30]) {
      await clickWhenEnabled(LABEL, "Next");
      await waitFor(() => expect(screen.getByText(`Offset ${offset}`)).toBeInTheDocument());
    }
    await waitFor(() => expect(rowNames(container)).toHaveLength(2));
    expect(pagerButton(LABEL, "Next")).toBeDisabled();
    expect(pagerButton(LABEL, "Previous")).toBeEnabled();
  });

  it("clears stale rows on a failed page and Retry re-reads the same offset", async () => {
    let failing = false;
    const fake = repositoryWorkbenchClient({
      pageCap: 10,
      fail: (url) => failing && url.includes("/language-inventory"),
    });
    const { container } = render(<RepositoryLanguagesTab client={fake.client} />, {
      wrapper: MemoryRouter,
    });
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));
    failing = true;
    await clickWhenEnabled(LABEL, "Next");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("boom");
    expect(rowNames(container)).toEqual([]);

    failing = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    const offsets = callsTo(fake.calls, "/language-inventory").map((url) => param(url, "offset"));
    expect(offsets).toEqual(["0", "10", "10"]);
  });
});

describe("Manifest dependency keyset paging", () => {
  const LABEL = "Manifest dependencies pagination";

  function cursorOf(url: string): string {
    return `${param(url, "after_observed_at") ?? ""}|${param(url, "after_fact_id") ?? ""}`;
  }

  it("walks two hops on keyset pairs and replays them on Previous", async () => {
    const fake = repositoryWorkbenchClient({ pageCap: 10 });
    const { container } = render(
      <RepositoryManifestSection client={fake.client} repositoryId={REPO} />,
    );
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));
    await clickWhenEnabled(LABEL, "Next");
    await clickWhenEnabled(LABEL, "Next");
    await waitFor(() => expect(screen.getByText(/^Page 3/)).toBeInTheDocument());
    await clickWhenEnabled(LABEL, "Previous");
    await clickWhenEnabled(LABEL, "Previous");
    await waitFor(() => expect(screen.getByText(/^Page 1/)).toBeInTheDocument());
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));

    const cursors = callsTo(fake.calls, "/manifest-dependencies").map(cursorOf);
    expect(cursors).toHaveLength(5);
    const [first, second, third, back, home] = cursors;
    expect(first).toBe("|");
    expect(second).not.toBe("|");
    expect(third).not.toBe(second);
    expect(back).toBe(second);
    expect(home).toBe("|");
    // Both halves of the keyset always travel together.
    for (const cursor of cursors.slice(1, 4)) {
      expect(cursor.startsWith("|")).toBe(false);
      expect(cursor.endsWith("|")).toBe(false);
    }
  });

  it("disables Next when the last keyset page carries no next_cursor", async () => {
    const fake = repositoryWorkbenchClient({ pageCap: 10 });
    const { container } = render(
      <RepositoryManifestSection client={fake.client} repositoryId={REPO} />,
    );
    for (const page of [2, 3, 4, 5]) {
      await clickWhenEnabled(LABEL, "Next");
      await waitFor(() =>
        expect(screen.getByText(new RegExp(`^Page ${page}`))).toBeInTheDocument(),
      );
    }
    await waitFor(() => expect(rowNames(container)).toHaveLength(8));
    expect(pagerButton(LABEL, "Next")).toBeDisabled();
    expect(pagerButton(LABEL, "Previous")).toBeEnabled();
  });

  it("clears rows on a failed page and Retry re-reads the same keyset pair", async () => {
    let failing = false;
    const fake = repositoryWorkbenchClient({
      pageCap: 10,
      fail: (url) => failing && url.includes("/manifest-dependencies"),
    });
    const { container } = render(
      <RepositoryManifestSection client={fake.client} repositoryId={REPO} />,
    );
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));
    failing = true;
    await clickWhenEnabled(LABEL, "Next");
    const alert = await screen.findByRole("alert");
    expect(rowNames(container)).toEqual([]);
    failing = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));
    const cursors = callsTo(fake.calls, "/manifest-dependencies").map(cursorOf);
    expect(cursors).toHaveLength(3);
    expect(cursors[2]).toBe(cursors[1]);
  });
});

describe("Deployed infrastructure cursor paging", () => {
  const LABEL = "Deployed infrastructure pagination";

  it("walks two hops on opaque cursors and stops at the last page", async () => {
    const fake = repositoryWorkbenchClient({ pageCap: 10 });
    const { container } = render(
      <RepositoryDeployedInfraSection client={fake.client} repositoryId={REPO} />,
    );
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));
    await clickWhenEnabled(LABEL, "Next");
    await clickWhenEnabled(LABEL, "Next");
    await waitFor(() => expect(screen.getByText("Page 3")).toBeInTheDocument());
    await clickWhenEnabled(LABEL, "Previous");
    await waitFor(() => expect(screen.getByText("Page 2")).toBeInTheDocument());
    await clickWhenEnabled(LABEL, "Next");
    await clickWhenEnabled(LABEL, "Next");
    await waitFor(() => expect(screen.getByText("Page 4")).toBeInTheDocument());
    await waitFor(() => expect(rowNames(container)).toHaveLength(3));
    expect(pagerButton(LABEL, "Next")).toBeDisabled();

    const cursors = callsTo(fake.calls, "/deployed-infrastructure").map(
      (url) => param(url, "cursor") ?? "",
    );
    expect(cursors[0]).toBe("");
    expect(cursors[3]).toBe(cursors[1]);
    expect(cursors[4]).toBe(cursors[2]);
    expect(new Set(cursors).size).toBe(4);
    expect(screen.queryByRole("note")).not.toBeInTheDocument();
  });

  it("says the result is partial when the server truncates without a cursor", async () => {
    const fake = repositoryWorkbenchClient({ pageCap: 10 });
    const partial = {
      get: async (url: string, init?: { readonly signal?: AbortSignal }) => {
        const env = (await fake.client.get(url, init)) as {
          data: Record<string, unknown> | null;
          truth: null;
          error: null;
        };
        if (env.data) delete env.data.next_cursor;
        return env;
      },
    } as unknown as EshuApiClient;
    const { container } = render(
      <RepositoryDeployedInfraSection client={partial} repositoryId={REPO} />,
    );
    await waitFor(() => expect(rowNames(container)).toHaveLength(10));
    expect(screen.getByRole("note")).toHaveTextContent(/partial/i);
    expect(screen.queryByLabelText(LABEL)).not.toBeInTheDocument();
  });
});
