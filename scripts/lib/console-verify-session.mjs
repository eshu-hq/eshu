// A live verification session: its own in-process Vite dev server for
// apps/console, headless Chromium, and the mock API the mocked e2e suite
// uses. There is deliberately no option to point at a real API and no tracing,
// so screenshots, snapshots, and logs cannot carry a real bearer token.

import { readFile, mkdir } from "node:fs/promises";
import { dirname, extname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import {
  createInvariantRecorder,
  describeStalledPage,
  formatViolations,
  redact,
} from "./console-verify-invariants.mjs";

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..", "..");
// Generous: the first load of a cold dev server transforms the whole app.
const NAVIGATION_TIMEOUT_MS = 60_000;
const READY_TIMEOUT_MS = 20_000;
const ACTION_TIMEOUT_MS = 5_000;
const CONNECTED_PILL = ".source-pill.src-connected";

// Vite takes the next free port when its default is busy, so the bound address
// is authoritative and a run never attaches to another worktree's server.
async function startConsoleServer() {
  const { createServer } = await import("vite");
  const server = await createServer({
    configFile: resolve(repoRoot, "apps/console/vite.config.ts"),
    logLevel: "error",
    server: { host: "127.0.0.1", strictPort: false },
  });
  await server.listen();
  const address = server.httpServer?.address();
  if (typeof address !== "object" || address === null || !address.port) {
    await server.close();
    throw new Error("console dev server did not report a port");
  }
  return { server, baseUrl: `http://127.0.0.1:${address.port}` };
}

const FEATURE_MAP_MODULE = "/src/e2e/featureMap.ts";

/** Read and validate the committed feature map through the console's parser. */
async function loadFeatures(server) {
  const { parseFeatureMap } = await server.ssrLoadModule(FEATURE_MAP_MODULE);
  const text = await readFile(resolve(repoRoot, "specs/console-feature-map.v1.yaml"), "utf8");
  return parseFeatureMap(text).features;
}

export async function listFeatures() {
  const { server } = await startConsoleServer();
  try {
    return await loadFeatures(server);
  } finally {
    await server.close();
  }
}

function sessionActions({ page, baseUrl, features, featureForPath, recorder, connectTimeoutMs }) {
  let current;
  let requested = new Set();
  page.on("request", (request) => {
    const { pathname } = new URL(request.url());
    if (pathname.startsWith("/eshu-api/")) {
      requested.add(`${request.method()} ${pathname.slice("/eshu-api".length)}`);
    }
  });

  const opened = () => {
    if (current === undefined) throw new Error("open a feature first");
    return current;
  };
  const settle = async () => {
    if (!(await recorder.settle())) {
      throw new Error("the page did not settle: requests are still in flight");
    }
  };
  const act = async (run) => {
    opened();
    await run();
    await settle();
  };
  const origin = new URL(baseUrl).origin;
  const first = (selector) => page.locator(selector).first();
  const timeout = { timeout: ACTION_TIMEOUT_MS };

  return {
    page,
    features,
    async open(id) {
      const feature = features.find((candidate) => candidate.id === id);
      if (feature === undefined) {
        throw new Error(`unknown feature "${id}" (run "list" for the ids)`);
      }
      current = feature;
      recorder.setFeature(id);
      recorder.forgetPending();
      requested = new Set();
      await page.goto(`${baseUrl}${feature.entry}`, {
        waitUntil: "domcontentloaded",
        timeout: NAVIGATION_TIMEOUT_MS,
      });
      await first(CONNECTED_PILL)
        .waitFor({ state: "visible", timeout: connectTimeoutMs })
        .catch(async (error) => {
          const [reason] = error.message.split("\n");
          const state = await describeStalledPage(page, recorder);
          throw new Error(`${id}: the source pill never showed connected: ${reason}\n${state}`, {
            cause: error,
          });
        });
      for (const selector of feature.invariants.visible) {
        await first(selector)
          .waitFor({ state: "visible", timeout: READY_TIMEOUT_MS })
          .catch(() => {
            throw new Error(`${id}: expected "${selector}" to be visible`);
          });
      }
      await settle();
      const missing = feature.invariants.requests.filter((entry) => !requested.has(entry));
      if (missing.length > 0) {
        throw new Error(`${id}: expected request(s) never sent: ${missing.join(", ")}`);
      }
    },
    click: (selector) => act(() => first(selector).click(timeout)),
    fill: (selector, value) => act(() => first(selector).fill(value, timeout)),
    select: (selector, value) => act(() => first(selector).selectOption(value, timeout)),
    observe: (selector) => act(() => first(selector).waitFor({ state: "visible", ...timeout })),
    interact({ action, target, value }) {
      return this[action](target, value);
    },
    async isActionable({ action, target }) {
      const element = first(target);
      // Short grace for a surface that renders just after its data arrives.
      const grace = { timeout: 2_000 };
      await element.waitFor({ state: "visible", ...grace }).catch(() => undefined);
      if (!(await element.isVisible()) || !(await element.isEnabled(timeout))) return false;
      if (action !== "click") return true;
      // A drawer or modal scrim can cover a visible, enabled target. A trial
      // click runs Playwright's hit-target check without clicking.
      return element.click({ trial: true, ...grace }).then(
        () => true,
        () => false,
      );
    },
    // The feature whose route the page is on. It becomes the current feature, so
    // capture and violation labels follow clicks and history moves.
    showing() {
      const url = new URL(page.url());
      if (url.origin !== origin) return undefined;
      const feature = featureForPath(features, url.pathname);
      if (feature !== undefined) {
        current = feature;
        recorder.setFeature(feature.id);
      }
      return feature?.id;
    },
    async history(direction) {
      const feature = opened();
      await (direction === "back" ? page.goBack() : page.goForward());
      // Walking past the first entry leaves the Console; return to the feature.
      if (!page.url().startsWith(baseUrl)) await this.open(feature.id);
      else {
        await settle();
        this.showing();
      }
    },
    async snapshot() {
      const { capture } = opened();
      await settle();
      return redact(await first(capture.target).ariaSnapshot(timeout));
    },
    async screenshot(path) {
      const { capture } = opened();
      if (![".png", ".jpg", ".jpeg"].includes(extname(path).toLowerCase())) {
        throw new Error("the screenshot path must end in .png or .jpg");
      }
      await settle();
      await mkdir(dirname(resolve(path)), { recursive: true });
      await first(capture.target).screenshot({ path: resolve(path), ...timeout });
    },
    async checkInvariants() {
      opened();
      await settle();
      const violations = recorder.violations();
      if (violations.length > 0) {
        throw new Error(
          `${violations.length} invariant violation(s)\n${formatViolations(violations)}`,
        );
      }
      return "ok: 0 console errors, 0 page errors, 0 HTTP 5xx";
    },
  };
}

/** connectTimeoutMs exists so the harness can provoke a stall quickly. */
export async function startSession({ connectTimeoutMs = NAVIGATION_TIMEOUT_MS } = {}) {
  const { server, baseUrl } = await startConsoleServer();
  let browser;
  const close = async () => {
    await browser?.close().catch(() => undefined);
    await server.close();
  };
  try {
    const features = await loadFeatures(server);
    const { featureForPath } = await server.ssrLoadModule(FEATURE_MAP_MODULE);
    const { installMockApi } = await server.ssrLoadModule("/e2e/mockApi.ts");
    const { chromium } = await import("playwright");
    browser = await chromium.launch();
    const context = await browser.newContext();
    await context.addInitScript(() => {
      window.localStorage.setItem(
        "eshu.console.environment",
        JSON.stringify({
          mode: "private",
          apiBaseUrl: "/eshu-api/",
          recentApiBaseUrls: ["/eshu-api/"],
        }),
      );
    });
    const page = await context.newPage();
    await installMockApi(page);
    const recorder = createInvariantRecorder();
    recorder.attach(page);
    const shared = { page, baseUrl, features, featureForPath, recorder };
    const actions = sessionActions({ ...shared, connectTimeoutMs });
    return { ...actions, close };
  } catch (error) {
    await close();
    throw error;
  }
}
