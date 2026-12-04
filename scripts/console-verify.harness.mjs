// Real-browser harness for scripts/console-verify.mjs: Vite, Chromium, and the
// mock API. Not collected by vitest (the root `npm test` job has no browsers);
// run it with `npm run console:verify:test`.

import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Readable } from "node:stream";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { runCli } from "./console-verify.mjs";
import { startSession } from "./lib/console-verify-session.mjs";

const run = promisify(execFile);
const cli = fileURLToPath(new URL("./console-verify.mjs", import.meta.url));
const featureMap = new URL("../specs/console-feature-map.v1.yaml", import.meta.url);
const SIGN_IN_TAB = 'role=tab[name="Sign-in policy"]';
const STATUS_API = "**/api/v0/status/collector-readiness*";
const TIMEOUT = { timeout: 120_000 };
const CLEAN = "ok: 0 console errors, 0 page errors, 0 HTTP 5xx";

let scratch;
before(async () => {
  scratch = await mkdtemp(join(tmpdir(), "console-verify-"));
});
after(() => rm(scratch, { recursive: true, force: true }));

async function runInProcess(argv, options = {}) {
  const out = [];
  const err = [];
  const code = await runCli(argv, {
    ...options,
    stdout: { write: (chunk) => out.push(chunk) },
    stderr: { write: (chunk) => err.push(chunk) },
  });
  return { code, stdout: out.join(""), stderr: err.join("") };
}

const seededConsoleError = (session) =>
  session.page.addInitScript(() => console.error("seeded console error Bearer sk-live-123"));

const seededPageError = (session) =>
  session.page.addInitScript(() => {
    setTimeout(() => {
      throw new Error("seeded page error");
    }, 0);
  });

const seededServerError = (session) =>
  session.page.route(STATUS_API, (route) => route.fulfill({ status: 503, body: "" }));

test("the CLI opens, snapshots, clicks, screenshots, and passes invariants", TIMEOUT, async () => {
  const shot = join(scratch, "admin.png");

  const { stdout } = await run(process.execPath, [
    cli,
    ...["open", "admin", "snapshot"],
    ...["click", SIGN_IN_TAB, "snapshot"],
    ...["screenshot", shot, "check-invariants"],
  ]);

  const [beforeClick, afterClick] = stdout.split(`ok: click ${SIGN_IN_TAB}`);
  assert.match(beforeClick, /tab "Providers" \[selected\]/);
  assert.match(afterClick, /tab "Sign-in policy" \[selected\]/);
  assert.ok(stdout.includes(CLEAN), stdout);
  const image = await readFile(shot);
  assert.equal(image.subarray(1, 4).toString("ascii"), "PNG");
  assert.ok(image.length > 5_000, `screenshot is only ${image.length} bytes`);
});

for (const [name, prepare, kind, detail] of [
  ["console error", seededConsoleError, "console-error", /seeded console error/],
  ["uncaught page error", seededPageError, "page-error", /seeded page error/],
  [
    "HTTP 5xx",
    seededServerError,
    "http-5xx",
    /503 GET \/eshu-api\/api\/v0\/status\/collector-readiness\n/,
  ],
]) {
  test(`check-invariants fails on a seeded ${name}`, TIMEOUT, async () => {
    const result = await runInProcess(["open", "status", "check-invariants"], { prepare });

    assert.equal(result.code, 1, result.stdout);
    assert.match(result.stderr, new RegExp(`\\[${kind}\\] status: `));
    assert.match(result.stderr, detail);
    assert.ok(!result.stderr.includes("sk-live-123"), "bearer token leaked");
    for (const other of ["page-error", "http-5xx"].filter((candidate) => candidate !== kind)) {
      assert.ok(!result.stderr.includes(`[${other}]`), result.stderr);
    }
    assert.ok(!result.stdout.includes(CLEAN));
  });
}

test("a violation survives opening another feature", TIMEOUT, async () => {
  const prepare = (session) =>
    session.page.route(
      "**/api/v0/status/operations*",
      (route) => route.fulfill({ status: 500, body: "" }),
      { times: 1 },
    );

  const result = await runInProcess(["open", "operations", "open", "catalog", "check-invariants"], {
    prepare,
  });

  assert.equal(result.code, 1, result.stdout);
  assert.match(result.stderr, /\[http-5xx\] operations: 500 GET/);
});

test("open fails when a mapped DOM or request invariant is not met", TIMEOUT, async () => {
  const ghost = (id, invariants) => (session) => {
    session.features.push({ ...session.features[0], id, entry: "/status", invariants });
  };

  const dom = await runInProcess(["open", "ghost-dom"], {
    prepare: ghost("ghost-dom", { visible: [".not-on-this-page"], requests: [] }),
  });
  const api = await runInProcess(["open", "ghost-api"], {
    prepare: ghost("ghost-api", { visible: [".page"], requests: ["GET /api/v0/never"] }),
  });

  assert.equal(dom.code, 1);
  assert.match(dom.stderr, /expected ".not-on-this-page" to be visible/);
  assert.equal(api.code, 1);
  assert.match(api.stderr, /never sent: GET \/api\/v0\/never/);
});

test("session mode keeps one browser across stdin lines", TIMEOUT, async () => {
  const lines = ["open admin\n", `click '${SIGN_IN_TAB}'\n`, "click .nope\n", "snapshot\n"];

  const result = await runInProcess(["session"], { stdin: Readable.from(lines) });

  assert.equal(result.code, 1, "the bad click must fail the session");
  assert.match(result.stderr, /FAIL click: /);
  assert.match(result.stdout, /tab "Sign-in policy" \[selected\]/);
});

test("a click target covered by an open drawer is not actionable", TIMEOUT, async () => {
  const filter = { action: "click", target: "role=button[name=/^code/]" };
  const session = await startSession();
  try {
    await session.open("dashboard");
    assert.equal(await session.isActionable(filter), true);
    await session.click('role=button[name="checkout-service"]');
    assert.equal(await session.isActionable(filter), false, "the drawer scrim covers it");
  } finally {
    await session.close();
  }
});

test("the session follows clicks and history to the displayed feature", TIMEOUT, async () => {
  const session = await startSession();
  try {
    await session.open("home");
    await session.click('a[href="/guided-questions"]');
    assert.equal(await session.showing(), "guided-questions");
    await session.history("back");
    assert.equal(await session.showing(), "home");
    await session.history("forward");
    assert.equal(await session.showing(), "guided-questions");
  } finally {
    await session.close();
  }
});

test("a source that never connects reports the pill, URL, and requests", TIMEOUT, async () => {
  const session = await startSession({ connectTimeoutMs: 15_000 });
  try {
    // Never answered, so the app stays in its connecting state.
    await session.page.route("**/api/v0/auth/browser-session*", () => {});
    await session.page.addInitScript(() => console.error("seeded boot error"));

    await assert.rejects(session.open("status"), ({ message }) => {
      assert.match(message, /^status: .*Timeout 15000ms exceeded/);
      assert.match(message, /\n {2}url: http:\/\/127\.0\.0\.1:\d+\/status\n/);
      assert.match(message, /source pill: class="source-pill src-connecting" text=".+"/);
      assert.match(message, /pending requests: .*GET \/eshu-api\/api\/v0\/auth\/browser-session/);
      assert.match(message, /\[console-error\] status: seeded boot error/);
      return true;
    });
  } finally {
    await session.close();
  }
});

// Counted here, not through loadFeatures, so that a loader which drops entries
// cannot lower the expectation along with the result.
async function mappedFeatureCount() {
  const lines = (await readFile(featureMap, "utf8")).split("\n");
  const json = lines.filter((line) => !line.trimStart().startsWith("#")).join("\n");
  return JSON.parse(json).features.length;
}

// features= is what explore was handed; opened= is the distinct features it
// opened. Both must equal the committed map.
async function assertSweptWholeMap(stdout) {
  const count = await mappedFeatureCount();
  const reported = [
    /^explore: seed=\d+ steps=\d+ features=(\d+)$/m,
    /^explore: ok seed=\d+ opened=(\d+) /m,
  ].map((line) => Number(line.exec(stdout)?.[1]));
  assert.deepEqual(reported, [count, count], `[features, opened] for a ${count}-entry map`);
}

test("the sweep check fails when only part of the map is loaded", TIMEOUT, async () => {
  // session.features is the array loadFeatures returned: keep two entries of it.
  const prepare = (session) => session.features.splice(2);

  const result = await runInProcess(["explore", "--seed", "12039", "--steps", "0"], { prepare });

  assert.equal(result.code, 0, result.stderr);
  assert.match(result.stdout, / features=2\n/);
  await assert.rejects(assertSweptWholeMap(result.stdout), assert.AssertionError);
});

// The sweep half of explore opens every mapped feature, asserts its invariants,
// and runs each mapped interaction, so this is also the map's accuracy proof.
test(
  "explore drives every mapped feature and a seeded walk cleanly",
  // 274 to 321 s locally; the headroom is for a slower CI runner.
  { timeout: 1_200_000 },
  async (t) => {
    const { stdout } = await run(
      process.execPath,
      [cli, "explore", "--seed", "12039", "--steps", "40"],
      // The signal kills the child when the test times out.
      { maxBuffer: 16 * 1024 * 1024, signal: t.signal },
    );

    assert.match(stdout, /explore: ok seed=12039 /);
    await assertSweptWholeMap(stdout);
  },
);

test("explore fails with a replayable seed on a violation", TIMEOUT, async () => {
  const result = await runInProcess(
    ["explore", "--seed", "5", "--steps", "0", "--feature", "status"],
    { prepare: seededServerError },
  );

  assert.equal(result.code, 1, result.stdout);
  assert.match(result.stderr, /\[http-5xx\]/);
  assert.match(result.stderr, /replay with: explore --seed 5 --steps 0 --feature status\n/);
});
