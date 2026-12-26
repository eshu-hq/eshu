import { act, fireEvent, render, screen } from "@testing-library/react";

import { GraphCanvas } from "./GraphCanvas";

describe("GraphCanvas", () => {
  it("uses an endpoint-neutral empty state for shared graph surfaces", () => {
    render(<GraphCanvas graph={{ nodes: [], edges: [] }} />);

    expect(screen.getByText("No graph rows returned from this source yet.")).toBeInTheDocument();
    expect(screen.queryByText(/code\/relationships/i)).not.toBeInTheDocument();
  });

  it("expands a seven-lane layered graph so node boxes do not overlap horizontally", () => {
    render(
      <GraphCanvas
        graph={{
          edges: [],
          nodes: Array.from({ length: 7 }, (_, col) => ({
            col,
            id: `node:${col}`,
            kind: "service",
            label: `node-${col}`,
          })),
        }}
      />,
    );

    expect(document.querySelector(".gcanvas-svg")).toHaveAttribute("viewBox", "0 0 1400 640");
  });

  it("fits a single-row layered graph inside compact viewport heights without pushing nodes below the fold", () => {
    render(
      <GraphCanvas
        graph={{
          edges: [],
          nodes: Array.from({ length: 7 }, (_, col) => ({
            col,
            id: `node:${col}`,
            kind: "service",
            label: `node-${col}`,
          })),
        }}
        height={280}
      />,
    );

    expect(document.querySelector(".gcanvas-svg")).toHaveAttribute("viewBox", "0 0 1400 280");
  });

  it("expands a dense layered lane so node boxes do not overlap vertically", () => {
    render(
      <GraphCanvas
        graph={{
          edges: [],
          nodes: Array.from({ length: 8 }, (_, index) => ({
            col: 0,
            id: `node:${index}`,
            kind: "instance",
            label: `node-${index}`,
          })),
        }}
      />,
    );

    const viewport = document.querySelector(".gcanvas-viewport");
    const graph = document.querySelector(".gcanvas-svg");
    expect(graph).toHaveAttribute("viewBox", "0 0 1080 648");
    expect(viewport).toHaveClass("is-scrollable");
    expect(graph).toHaveStyle({ height: "648px", width: "1080px" });
  });

  it("keeps dense evidence labels at a readable initial scale inside a scrollable viewport", () => {
    render(
      <GraphCanvas
        graph={{
          edges: [],
          nodes: Array.from({ length: 29 }, (_, index) => ({
            col: 6,
            id: `cloud:${index}`,
            kind: "aws",
            label: `cloud-resource-${index}`,
          })),
        }}
        height={590}
      />,
    );

    const viewport = document.querySelector(".gcanvas-viewport");
    const graph = document.querySelector(".gcanvas-svg");
    expect(graph).toHaveAttribute("viewBox", "0 0 1080 2160");
    expect(viewport).toHaveClass("is-scrollable");
    expect(viewport).toHaveAttribute("tabindex", "0");
    expect(graph).toHaveStyle({ height: "2160px", width: "1080px" });

    fireEvent.wheel(graph!, { deltaY: 120 });
    expect(screen.getByText("100%")).toBeInTheDocument();
    fireEvent.wheel(graph!, { ctrlKey: true, deltaY: -120 });
    expect(screen.getByText("112%")).toBeInTheDocument();
  });

  it("exposes selectable graph nodes to keyboard and assistive technology", () => {
    const onSelect = vi.fn();
    render(
      <GraphCanvas
        graph={{
          edges: [],
          nodes: [
            {
              col: 0,
              id: "instance:catalog:prod",
              kind: "instance",
              label: "prod",
              sub: "runtime instance",
            },
          ],
        }}
        onSelect={onSelect}
      />,
    );

    const node = screen.getByRole("button", { name: "prod — runtime instance" });
    act(() => node.focus());
    fireEvent.keyDown(node, { key: "Enter" });
    fireEvent.keyDown(node, { key: " " });

    expect(node).toHaveFocus();
    expect(onSelect).toHaveBeenCalledTimes(2);
  });

  it("clips long node labels and subtitles with exact per-variant bounds and exposes a full tooltip title", () => {
    const { container } = render(
      <GraphCanvas
        graph={{
          edges: [],
          nodes: [
            {
              col: 0,
              hero: true,
              id: "hero-svc",
              kind: "service",
              label: "android-github-runner",
              sub: "workload:repository:r_2136d26e:android-github-runner",
            },
            {
              col: 0,
              hero: true,
              id: "hero-vuln",
              kind: "vuln",
              label: "CVE-2026-99999-very-long",
              sub: "critical",
            },
            {
              col: 1,
              id: "std-svc",
              kind: "service",
              label: "checkout-api-service",
              sub: "service",
            },
            {
              col: 1,
              id: "std-vuln",
              kind: "vuln",
              label: "CVE-2026-11111-very-long",
              sub: "high",
            },
          ],
        }}
      />,
    );

    const gnodes = Array.from(container.querySelectorAll(".gnode"));
    expect(gnodes).toHaveLength(4);
    const clipWidthFor = (gnode: Element): number => {
      const clippedGroup = gnode.querySelector("g[clip-path]");
      const clipId = clippedGroup?.getAttribute("clip-path")?.match(/url\(#([^)]+)\)/)?.[1];
      expect(clipId).toBeTruthy();
      const clipRect = container.querySelector(`clipPath[id="${clipId}"] rect`);
      return Number(clipRect?.getAttribute("width"));
    };

    expect(clipWidthFor(gnodes[0]!)).toBe(150);
    expect(clipWidthFor(gnodes[1]!)).toBe(134);
    expect(clipWidthFor(gnodes[2]!)).toBe(130);
    expect(clipWidthFor(gnodes[3]!)).toBe(114);
    expect(gnodes[0]!.querySelector("title")?.textContent).toBe(
      "android-github-runner — workload:repository:r_2136d26e:android-github-runner",
    );
    expect(gnodes[2]!.textContent).toContain("checkout-api-service service");
  });
});
