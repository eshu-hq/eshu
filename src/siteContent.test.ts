// @vitest-environment node
import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";

import { describe, expect, it } from "vitest";

import { siteContent } from "./siteContent";
import * as siteLinks from "./siteContentLinks";

function readRepoFile(relativePath: string): string {
  return readFileSync(resolve(__dirname, "..", relativePath), "utf8");
}

function readPngDimensions(relativePath: string): { width: number; height: number } {
  const buf = readFileSync(resolve(__dirname, "..", relativePath));
  const pngSignature = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  expect(buf.subarray(0, 8).equals(pngSignature)).toBe(true);
  expect(buf.subarray(12, 16).toString("ascii")).toBe("IHDR");
  return {
    width: buf.readUInt32BE(16),
    height: buf.readUInt32BE(20),
  };
}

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
    expect(serialized).toContain("eshu-api");
    expect(serialized).toContain("eshu-mcp");
    expect(serialized).toContain("eshu-cli");
  });

  it("blocks stale counts and pre-decoupling phrasing across index.html, siteContent, and PlatformSections", () => {
    const indexHtml = readRepoFile("index.html");
    const platformSections = readRepoFile("src/PlatformSections.tsx");
    const combined = `${indexHtml}\n${JSON.stringify(siteContent)}\n${platformSections}`;

    for (const stale of [
      "173 tools",
      "173 read-only",
      "173 MCP",
      "147 MCP tools",
      "147 tools",
      "42 Console",
      "42-page Console",
      "42 product & admin pages",
      "31 repositories",
      "31 Repositories",
      "31-repo",
      "31 org repos",
      "31 microservices",
      "24 collectors",
      "24 read-only collector",
      "22 languages",
      "22 langs",
      "22 source languages",
      "One core stack",
    ]) {
      expect(combined, `stale reference found: ${stale}`).not.toContain(stale);
    }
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

  it("matches single-source-of-truth facts against repo ground truth and index.html metadata", () => {
    const { facts } = siteContent;
    const metricsByLabel = Object.fromEntries(siteContent.metrics.map((m) => [m.label, m.value]));

    const surfaceInventory = JSON.parse(
      readRepoFile("go/internal/capabilitycatalog/data/surface-inventory.generated.json"),
    ) as { surfaces: Array<{ category: string; name: string }> };
    const catalog = JSON.parse(
      readRepoFile("go/internal/capabilitycatalog/data/catalog.generated.json"),
    ) as { entries: unknown[] };
    const appRoutePathsSrc = readRepoFile("apps/console/src/appRoutePaths.ts");
    const appRouteCount = [...appRoutePathsSrc.matchAll(/^\s+[a-zA-Z0-9_]+:\s*"/gm)].length;
    const repositoriesDoc = readRepoFile("REPOSITORIES.md");
    const readmeDoc = readRepoFile("README.md");

    const apiRouteCount = surfaceInventory.surfaces.filter(
      (s) => s.category === "api_route",
    ).length;
    const reducerDomainCount = surfaceInventory.surfaces.filter(
      (s) => s.category === "reducer_domain",
    ).length;
    const cliCommandCount = surfaceInventory.surfaces.filter(
      (s) => s.category === "command",
    ).length;
    const inventoryCollectorLanes = surfaceInventory.surfaces
      .filter((s) => s.category === "collector")
      .map((s) => s.name)
      .sort();

    expect(facts.mcpToolsRegistered).toBe(228);
    expect(facts.mcpToolsProductionProfile).toBe(224);
    expect(readmeDoc).toContain(`${facts.mcpToolsRegistered}-tool registry`);
    expect(readmeDoc).toContain(`${facts.mcpToolsProductionProfile}`);

    expect(facts.httpApiRoutes).toBe(apiRouteCount);
    expect(facts.correlationPipelines).toBe(reducerDomainCount);
    expect(facts.consolePages).toBe(appRouteCount);
    expect(facts.programmingLanguages).toBe(20);
    expect(facts.optionalStandaloneCollectors).toBe(19);
    expect(facts.experimentalCollectors).toBe(1);
    expect(facts.productRepos).toBe(34);
    expect(facts.orgRepos).toBe(35);
    expect(facts.verifiedCapabilities).toBe(208);
    expect(facts.verifiedCapabilities).toBe(catalog.entries.length);
    expect(facts.cliCommandFamilies).toBe(cliCommandCount);
    expect(
      surfaceInventory.surfaces.some((s) => s.category === "command" && s.name === "skillgen"),
    ).toBe(false);
    expect(
      surfaceInventory.surfaces.some(
        (s) => s.category === "command" && s.name === "parser-admission-doc",
      ),
    ).toBe(false);
    expect(
      surfaceInventory.surfaces.some(
        (s) => s.category === "command" && s.name === "proof-of-value",
      ),
    ).toBe(false);
    expect(
      surfaceInventory.surfaces.some((s) => s.category === "command" && s.name === "search-bench"),
    ).toBe(false);
    expect(
      surfaceInventory.surfaces.some(
        (s) => s.category === "command" && s.name === "audit-preflight",
      ),
    ).toBe(false);
    expect(
      surfaceInventory.surfaces.some(
        (s) => s.category === "command" && s.name === "collector-synth-zero",
      ),
    ).toBe(false);

    expect(repositoriesDoc).toContain(`${facts.productRepos} product repositories`);
    expect(repositoriesDoc).toContain(`${facts.orgRepos} active public repositories`);

    expect(metricsByLabel["Read-only MCP tools"]).toBe(String(facts.mcpToolsRegistered));
    expect(metricsByLabel["HTTP API routes"]).toBe(String(facts.httpApiRoutes));
    expect(metricsByLabel["Correlation pipelines"]).toBe(String(facts.correlationPipelines));
    expect(metricsByLabel["Console UI pages"]).toBe(String(facts.consolePages));
    expect(metricsByLabel["Programming languages"]).toBe(String(facts.programmingLanguages));
    expect(metricsByLabel["Optional collectors"]).toBe(String(facts.optionalStandaloneCollectors));

    expect(siteContent.readinessLegend).toHaveLength(4);
    expect(siteContent.collectors.map((c) => c.lane).sort()).toEqual(inventoryCollectorLanes);
    const cloudflare = siteContent.collectors.find((c) => c.lane === "cloudflare");
    expect(cloudflare).toMatchObject({
      category: "Cloud & IaC",
      lane: "cloudflare",
      readiness: "gated",
    });

    const indexHtml = readRepoFile("index.html");
    const normalizedHtml = indexHtml.replace(/\s+/g, " ");
    expect(normalizedHtml).toContain(`<title>${facts.pageTitle}</title>`);
    expect(normalizedHtml).toContain(`name="description" content="${facts.metaDescription}"`);
    expect(normalizedHtml).toContain(`<link rel="canonical" href="${facts.canonicalUrl}" />`);
    expect(normalizedHtml).toContain('<meta property="og:type" content="website" />');
    expect(normalizedHtml).toContain(`<meta property="og:url" content="${facts.canonicalUrl}" />`);
    expect(normalizedHtml).toContain(
      `<meta property="og:site_name" content="${facts.siteName}" />`,
    );
    expect(normalizedHtml).toContain(`<meta property="og:title" content="${facts.ogTitle}" />`);
    expect(normalizedHtml).toContain(
      `<meta property="og:description" content="${facts.ogDescription}" />`,
    );
    expect(normalizedHtml).toContain(
      `<meta property="og:image" content="${facts.socialPreviewUrl}" />`,
    );
    expect(normalizedHtml).toContain(
      `<meta property="og:image:width" content="${facts.socialPreviewWidth}" />`,
    );
    expect(normalizedHtml).toContain(
      `<meta property="og:image:height" content="${facts.socialPreviewHeight}" />`,
    );
    expect(normalizedHtml).toContain(
      `<meta property="og:image:alt" content="${facts.socialPreviewAlt}" />`,
    );
    expect(normalizedHtml).toContain('<meta name="twitter:card" content="summary_large_image" />');
    expect(normalizedHtml).toContain(`<meta name="twitter:title" content="${facts.ogTitle}" />`);
    expect(normalizedHtml).toContain(
      `<meta name="twitter:description" content="${facts.ogDescription}" />`,
    );
    expect(normalizedHtml).toContain(
      `<meta name="twitter:image" content="${facts.socialPreviewUrl}" />`,
    );
    expect(normalizedHtml).toContain('<link rel="icon" href="/favicon.ico"');
  });

  it("ships crawlable robots.txt, sitemap.xml, favicon.ico, and exact 1200x630 social preview PNG", () => {
    const { facts } = siteContent;
    const robots = readRepoFile("public/robots.txt");
    expect(robots).toContain("User-agent: *");
    expect(robots).toContain("Allow: /");
    expect(robots).toContain(`Sitemap: ${facts.siteUrl}/sitemap.xml`);

    const sitemap = readRepoFile("public/sitemap.xml");
    expect(sitemap).toContain('xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"');
    expect(sitemap).toContain(`<loc>${facts.canonicalUrl}</loc>`);
    // Sitemaps must stay single-host per sitemaps.org, and docs.geteshu.com
    // remains excluded until external Cloudflare Pages DNS setup completes.
    expect(sitemap).not.toContain(facts.docsSiteUrl);

    const favicon = readFileSync(resolve(__dirname, "..", "public/favicon.ico"));
    expect(favicon.subarray(0, 4).equals(Buffer.from([0x00, 0x00, 0x01, 0x00]))).toBe(true);

    const dimensions = readPngDimensions("public/brand/eshu-social-preview-1200x630.png");
    expect(dimensions).toEqual({
      width: facts.socialPreviewWidth,
      height: facts.socialPreviewHeight,
    });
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
    expect(demoCommands).toContain("scripts/install.sh");
    expect(demoCommands).toContain("eshu-deploy");
    expect(demoCommands).toContain("eshu demo up");

    const deployTab = siteContent.quickstartTabs[1];
    expect(deployTab.prerequisites).toContain("eshu-cli");
    const deployCommands = deployTab.commands.join("\n");
    expect(deployCommands).toContain("eshu-deploy");
    expect(deployCommands).toContain("ESHU_API_KEY");
    expect(deployCommands).toContain("docker compose -f compose/docker-compose.yaml up -d");

    const mcpTab = siteContent.quickstartTabs[2];
    expect(mcpTab.prerequisites).toContain("core eshu");
    const mcpCommands = mcpTab.commands.join("\n");
    expect(mcpCommands).toContain(
      "eshu mcp setup --hosted --platform claude --auth shared-key --write",
    );
    expect(mcpCommands).toContain("eshu local hooks install");
    expect(mcpCommands).toContain("eshu local hooks snippet");
    expect(mcpCommands).not.toContain("eshu local mcp --worktree");
    expect(mcpCommands).toContain("ESHU_MCP_TOOL_SURFACE=router");
    expect(mcpCommands).not.toContain("export ESHU_MCP_TOOL_SURFACE=router");
    expect(mcpCommands).not.toContain("install-local-binaries.sh");
  });

  it("points every repository blob link in siteContentLinks at an existing file", () => {
    const prefix = "https://github.com/eshu-hq/eshu/blob/main/";
    const blobLinks = Object.entries(siteLinks).filter(
      ([, href]) => typeof href === "string" && href.startsWith(prefix),
    );
    expect(blobLinks.length).toBeGreaterThan(0);
    for (const [name, href] of blobLinks) {
      const relPath = href.slice(prefix.length).split("#")[0];
      expect(existsSync(resolve(__dirname, "..", relPath)), `${name} -> ${relPath}`).toBe(true);
    }
  });
});
