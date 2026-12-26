import mermaid from "mermaid";
import { describe, expect, it } from "vitest";

import { renderMermaid } from "./mermaid";

describe("renderMermaid (unmocked Mermaid runtime)", () => {
  it("renders a flowchart to valid SVG with node labels and zero Mermaid 13 config warnings", async () => {
    const source = "flowchart LR\nA[Checkout] --> B[Payments]";
    const svg = await renderMermaid("mermaid-live-1", source);

    const container = document.createElement("div");
    container.innerHTML = svg;
    const svgEl = container.querySelector("svg");
    expect(svgEl).not.toBeNull();
    expect(svgEl?.getAttribute("id")).toBe("mermaid-live-1");
    expect(svgEl?.textContent).toContain("Checkout");
    expect(svgEl?.textContent).toContain("Payments");

    const parsed = await mermaid.parse(source);
    expect(parsed).toEqual(expect.objectContaining({ diagramType: "flowchart-v2", warnings: [] }));
  });

  it("sanitizes untrusted HTML, scripts, and javascript: click bindings under strict security", async () => {
    const unsafeSource = [
      "flowchart LR",
      '  A["<img src=x onerror=alert(1)>Checkout"] --> B["<script>alert(2)</script>Payments"]',
      '  click A "javascript:alert(3)" "bad"',
    ].join("\n");

    const svg = await renderMermaid("mermaid-live-sec", unsafeSource);

    const container = document.createElement("div");
    container.innerHTML = svg;
    const svgEl = container.querySelector("svg");
    expect(svgEl).not.toBeNull();
    expect(container.querySelectorAll("script, img, iframe, object, foreignObject")).toHaveLength(
      0,
    );

    for (const el of Array.from(container.querySelectorAll("*"))) {
      for (const attr of Array.from(el.attributes)) {
        expect(attr.name.toLowerCase()).not.toMatch(/^on/);
        expect(attr.value.toLowerCase()).not.toContain("javascript:");
      }
    }
  });

  it("rejects malformed Mermaid syntax so callers can fall back to source", async () => {
    await expect(
      renderMermaid("mermaid-live-invalid", "not a valid diagram !!!"),
    ).rejects.toThrow();
  });
});
