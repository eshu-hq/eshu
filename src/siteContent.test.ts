import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { describe, expect, it } from "vitest";

import { siteContent } from "./siteContent";

describe("siteContent", () => {
  it("exposes accurate launch positioning, primary CTAs, and zero internal links", () => {
    expect(siteContent.hero.heading).toContain("organizational knowledge base");
    expect(siteContent.hero.copyCommand).toBe("eshu demo up");
    expect(siteContent.hero.primaryCta).toEqual({
      label: "Try it locally",
      href: "#try-it",
    });
    expect(siteContent.hero.secondaryCta.label).toBe("Read the docs");
    expect(siteContent.hero.secondaryCta.href).toBe(siteContent.links.docs);
    expect(siteContent.links.docs).toBe(
      "https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md",
    );

    const serialized = JSON.stringify(siteContent);
    expect(serialized).not.toContain("docs/internal/");
    expect(serialized).not.toContain("147 MCP tools");
    expect(serialized).not.toContain("147 tools");
  });

  it("does not include named vendor comparisons", () => {
    const serialized = JSON.stringify(siteContent);
    for (const vendor of [
      "Snyk",
      "Wiz",
      "Sourcegraph",
      "Firefly",
      "Morpheus",
      "Firehydrant",
      "incident.io",
    ]) {
      expect(serialized).not.toContain(vendor);
    }
  });

  it("matches verified platform surface counts, readiness legend, and all 24 collector lanes", () => {
    const metricsByLabel = Object.fromEntries(siteContent.metrics.map((m) => [m.label, m.value]));
    expect(metricsByLabel["Read-only MCP tools"]).toBe("173");
    expect(metricsByLabel["HTTP API routes"]).toBe("281");
    expect(metricsByLabel["Correlation pipelines"]).toBe("88");
    expect(metricsByLabel["Console UI pages"]).toBe("42");
    expect(metricsByLabel["Source languages"]).toBe("22");
    expect(metricsByLabel["Read-only collectors"]).toBe("24");

    expect(siteContent.readinessLegend).toHaveLength(4);
    expect(siteContent.collectors).toHaveLength(24);
    const lanes = new Set(siteContent.collectors.map((c) => c.lane));
    expect(lanes.size).toBe(24);
    const cloudflare = siteContent.collectors.find((c) => c.lane === "cloudflare");
    expect(cloudflare).toMatchObject({
      category: "Cloud & IaC",
      lane: "cloudflare",
      readiness: "gated",
    });

    const indexHtml = readFileSync(resolve(__dirname, "..", "index.html"), "utf8");
    expect(indexHtml).toContain(`${siteContent.collectors.length} read-only collector lanes`);

    const surfaceInventory = JSON.parse(
      readFileSync(
        resolve(
          __dirname,
          "..",
          "go/internal/capabilitycatalog/data/surface-inventory.generated.json",
        ),
        "utf8",
      ),
    ) as { surfaces: Array<{ category: string; name: string }> };
    const inventoryCollectorLanes = surfaceInventory.surfaces
      .filter((s) => s.category === "collector")
      .map((s) => s.name)
      .sort();
    expect(siteContent.collectors.map((c) => c.lane).sort()).toEqual(inventoryCollectorLanes);
    expect(metricsByLabel["Read-only collectors"]).toBe(String(inventoryCollectorLanes.length));
    expect(siteContent.pipeline[0]?.label).toBe(
      `Sources & ${inventoryCollectorLanes.length} collectors`,
    );
  });

  it("includes organizational roles, rollout phases, Day-2 ops facts, and valid hero traces", () => {
    expect(siteContent.roleScenarios.map((r) => r.role)).toEqual([
      "Support & Sysadmin",
      "Software Engineer",
      "SecOps & AppSec",
      "SRE & On-Call",
      "Platform Engineer",
      "CTO & VP Engineering",
    ]);
    expect(siteContent.rolloutPhases.map((p) => p.phase)).toEqual(["Day 1", "Week 1", "Month 1"]);
    expect(siteContent.opsFacts).toHaveLength(4);

    const validNodeIds = new Set(siteContent.demoTrace.nodes.map((n) => n.id));
    for (const trace of siteContent.heroTraces) {
      expect(trace.sourceScope.length).toBeGreaterThan(0);
      for (const id of trace.activeNodeIds) {
        expect(validNodeIds.has(id)).toBe(true);
      }
    }
  });

  it("covers all six capability pillars, five surfaces, and quickstart prerequisites", () => {
    expect(siteContent.capabilityTabs).toHaveLength(6);
    expect(siteContent.surfaces.map((s) => s.title)).toEqual([
      "MCP Server",
      "Self-Hosted Console",
      "CLI",
      "HTTP API",
      "Go Collector SDK & Host",
    ]);
    for (const tab of siteContent.quickstartTabs) {
      expect(tab.prerequisites.length).toBeGreaterThan(0);
    }
    const demoCommands = siteContent.quickstartTabs[0].commands.join("\n");
    expect(demoCommands).toContain('export PATH="$(go env GOPATH)/bin:$PATH"');
    expect(demoCommands).toContain("eshu-deploy");
    expect(demoCommands).toContain("eshu demo up");

    const deployCommands = siteContent.quickstartTabs[1].commands.join("\n");
    expect(deployCommands).toContain("eshu-deploy");
    expect(deployCommands).toContain("docker compose up -d");

    const mcpCommands = siteContent.quickstartTabs[2].commands.join("\n");
    expect(mcpCommands).toContain("git clone https://github.com/eshu-hq/eshu");
    expect(mcpCommands).toContain('export PATH="$(go env GOPATH)/bin:$PATH"');
    expect(mcpCommands).toContain("ESHU_MCP_TOOL_SURFACE=router");
    expect(mcpCommands).not.toContain("export ESHU_MCP_TOOL_SURFACE=router");
  });
});
