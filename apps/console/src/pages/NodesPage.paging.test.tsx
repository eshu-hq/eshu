// Server-paging proofs for the /nodes inventory (#12818): 2-hop Next/Previous
// on the exact request offsets, Next disabled from the server's last-page
// signal, stale rows cleared on a failed page, Retry re-reading the same
// offset, and the page-size / search controls resetting the history.
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { param, renderNodes, rowNames } from "../test/nodesPageHarness";
import { nodesWorkbenchClient } from "../test/nodesWorkbenchClient";

const LABEL = "Graph entities pagination";

function pagerButton(name: "Previous" | "Next"): HTMLElement {
  return within(screen.getByLabelText(LABEL)).getByRole("button", { name });
}

async function click(name: "Previous" | "Next"): Promise<void> {
  await waitFor(() => expect(pagerButton(name)).toBeEnabled());
  fireEvent.click(pagerButton(name));
}

describe("Nodes inventory offset paging", () => {
  it("walks two hops forward and back on the exact offsets", async () => {
    const fake = nodesWorkbenchClient({ pageCap: 20 });
    const { container } = renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(rowNames(container)).toHaveLength(20));
    expect(screen.getByText("rows 1–20")).toBeInTheDocument();
    const firstPage = rowNames(container);

    await click("Next");
    await waitFor(() => expect(screen.getByText("rows 21–40")).toBeInTheDocument());
    await click("Next");
    await waitFor(() => expect(screen.getByText("rows 41–60")).toBeInTheDocument());
    await click("Previous");
    await click("Previous");
    await waitFor(() => expect(screen.getByText("rows 1–20")).toBeInTheDocument());
    await waitFor(() => expect(rowNames(container)).toEqual(firstPage));

    const offsets = fake.inventoryCalls().map((url) => param(url, "offset"));
    expect(offsets).toEqual(["0", "20", "40", "20", "0"]);
    expect(fake.inventoryCalls().every((url) => param(url, "kind") === "services")).toBe(true);
  });

  it("hides the pager when the whole kind fits one page", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = renderNodes(fake.client, "/nodes?kind=environments");
    await waitFor(() => expect(rowNames(container)).toHaveLength(6));
    expect(screen.queryByLabelText(LABEL)).not.toBeInTheDocument();
    expect(screen.queryByText(/More rows follow this page/)).not.toBeInTheDocument();
  });

  it("discloses truncation and disables Next from the server's last-page signal", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(rowNames(container)).toHaveLength(50));
    expect(screen.getByText(/More rows follow this page/)).toBeInTheDocument();

    await click("Next");
    await waitFor(() => expect(screen.getByText("rows 51–100")).toBeInTheDocument());
    expect(screen.getByText(/More rows follow this page/)).toBeInTheDocument();
    await click("Next");
    await waitFor(() => expect(screen.getByText("rows 101–120")).toBeInTheDocument());
    expect(pagerButton("Next")).toBeDisabled();
    expect(pagerButton("Previous")).toBeEnabled();
    expect(screen.queryByText(/More rows follow this page/)).not.toBeInTheDocument();
  });

  it("clears stale rows on a failed page and Retry re-reads the same offset", async () => {
    let failures = 0;
    const fake = nodesWorkbenchClient({
      pageCap: 20,
      fail: (url) => {
        if (param(url, "offset") === "20" && failures < 1) {
          failures += 1;
          return true;
        }
        return false;
      },
    });
    const { container } = renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(rowNames(container)).toHaveLength(20));
    const firstPage = rowNames(container);

    await click("Next");
    expect(await screen.findByRole("alert")).toHaveTextContent("backend_error: boom");
    expect(rowNames(container)).toEqual([]);
    for (const stale of firstPage.slice(0, 3)) {
      expect(screen.queryByText(stale)).not.toBeInTheDocument();
    }
    // The filter controls survive the failure.
    expect(screen.getByRole("button", { name: /Services 120/ })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(rowNames(container)).toHaveLength(20));
    expect(rowNames(container)).not.toEqual(firstPage);
    const offsets = fake.inventoryCalls().map((url) => param(url, "offset"));
    expect(offsets).toEqual(["0", "20", "20"]);

    await click("Previous");
    await waitFor(() => expect(rowNames(container)).toEqual(firstPage));
  });

  it("keeps Previous reachable from a failed later page without a successful Retry", async () => {
    const fake = nodesWorkbenchClient({
      pageCap: 20,
      fail: (url) => param(url, "offset") === "20",
    });
    const { container } = renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(rowNames(container)).toHaveLength(20));
    const firstPage = rowNames(container);

    await click("Next");
    expect(await screen.findByRole("alert")).toHaveTextContent("backend_error: boom");
    expect(pagerButton("Next")).toBeDisabled();
    await click("Previous");
    await waitFor(() => expect(rowNames(container)).toEqual(firstPage));
    expect(fake.inventoryCalls().map((url) => param(url, "offset"))).toEqual(["0", "20", "0"]);
  });

  it("resets to the first page when the page size or search changes", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(rowNames(container)).toHaveLength(50));
    await click("Next");
    await waitFor(() => expect(screen.getByText("rows 51–100")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Rows per page"), { target: { value: "25" } });
    await waitFor(() => expect(rowNames(container)).toHaveLength(25));
    const afterSize = fake.inventoryCalls().at(-1) ?? "";
    expect(param(afterSize, "limit")).toBe("25");
    expect(param(afterSize, "offset")).toBe("0");

    await click("Next");
    await waitFor(() => expect(screen.getByText("rows 26–50")).toBeInTheDocument());
    fireEvent.change(screen.getByPlaceholderText(/Find a node/i), { target: { value: "service" } });
    await waitFor(() => expect(param(fake.inventoryCalls().at(-1) ?? "", "q")).toBe("service"));
    expect(param(fake.inventoryCalls().at(-1) ?? "", "offset")).toBe("0");
  });

  it("aborts the in-flight read when the kind changes", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(fake.signals.length).toBeGreaterThan(0));
    const first = fake.signals[0];
    fireEvent.click(await screen.findByRole("button", { name: /Repositories 64/ }));
    await waitFor(() => expect(fake.signals.length).toBeGreaterThan(1));
    expect(first?.aborted).toBe(true);
  });
});
