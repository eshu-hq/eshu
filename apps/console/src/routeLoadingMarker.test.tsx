import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { render } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { vi } from "vitest";

import { WorkspacePage } from "./pages/WorkspacePage";

// The per-page e2e gate treats data-page-loading as "the real page is not here
// yet". A placeholder without it would let a check pass while still loading.
describe("route loading marker", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    window.localStorage.clear();
  });

  it("marks every route-level Suspense fallback", () => {
    const source = readFileSync(resolve(process.cwd(), "apps/console/src/appRoutes.tsx"), "utf8");
    const fallbacks = source.split("fallback={").slice(1);

    expect(fallbacks.length).toBeGreaterThan(0);
    for (const fallback of fallbacks) {
      expect(fallback.trimStart().replace(/^\(\s*/, "")).toMatch(
        /^<(PageLoading\b|span data-page-loading)/,
      );
    }
  });

  it("marks the workspace page's own data-loading state", () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(() => new Promise<Response>(() => undefined)),
    );
    window.localStorage.setItem(
      "eshu.console.environment",
      JSON.stringify({ mode: "private", apiBaseUrl: "/eshu-api/", recentApiBaseUrls: [] }),
    );

    const { container } = render(
      <MemoryRouter initialEntries={["/workspace/services/checkout-api"]}>
        <Routes>
          <Route element={<WorkspacePage />} path="/workspace/:entityKind/:entityId" />
        </Routes>
      </MemoryRouter>,
    );

    expect(container.querySelector("[data-page-loading]")).not.toBeNull();
  });
});
