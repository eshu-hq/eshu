import { describe, expect, it } from "vitest";

import config from "./vite.config";

function getManualChunks() {
  const output = config.build?.rollupOptions?.output;
  if (!output || Array.isArray(output) || typeof output.manualChunks !== "function") {
    throw new Error("expected build.rollupOptions.output.manualChunks function");
  }
  return output.manualChunks;
}

describe("console vite manualChunks", () => {
  const manualChunks = getManualChunks();
  const meta = { getModuleInfo: () => null, getModuleIds: () => [][Symbol.iterator]() };

  it("groups react, react-dom entry, and react-router into react-vendor while leaving react-dom/client out", () => {
    expect(manualChunks("/repo/node_modules/react/index.js", meta)).toBe("react-vendor");
    expect(manualChunks("/repo/node_modules/react-router/dist/production/index.js", meta)).toBe(
      "react-vendor",
    );
    expect(manualChunks("/repo/node_modules/react-dom/cjs/react-dom.production.js", meta)).toBe(
      "react-vendor",
    );
    expect(manualChunks("/repo/node_modules/react-dom/client.js", meta)).toBeUndefined();
    expect(
      manualChunks("/repo/node_modules/react-dom/cjs/react-dom-client.production.js", meta),
    ).toBeUndefined();
  });

  it("assigns d3 and lucide-react packages to their dedicated vendor chunks", () => {
    expect(manualChunks("/repo/node_modules/d3/src/index.js", meta)).toBe("d3");
    expect(manualChunks("/repo/node_modules/d3-force/src/simulation.js", meta)).toBe("d3");
    expect(manualChunks("/repo/node_modules/lucide-react/dist/esm/icons/x.mjs", meta)).toBe(
      "icons",
    );
  });

  it("leaves lazy diagram libraries and application modules on automatic chunk splitting", () => {
    expect(manualChunks("/repo/node_modules/mermaid/dist/mermaid.core.mjs", meta)).toBeUndefined();
    expect(manualChunks("/repo/node_modules/@mermaid-js/core/dist/index.js", meta)).toBeUndefined();
    expect(manualChunks("/repo/apps/console/src/pages/StatusPage.tsx", meta)).toBeUndefined();
  });
});
