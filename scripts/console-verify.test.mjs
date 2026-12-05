// @vitest-environment node

// Browser-free contract tests for the Console verification CLI. They run in the
// root `npm test` job, which installs no browsers, so nothing here may start
// Vite or Chromium. The real-browser proof is scripts/console-verify.harness.mjs.

import { spawnSync } from "node:child_process";
import { EventEmitter } from "node:events";
import { mkdtempSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Readable } from "node:stream";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

import { runCli } from "./console-verify.mjs";
import { parseSteps, tokenizeLine, UsageError } from "./lib/console-verify-commands.mjs";
import { createRandom, explore } from "./lib/console-verify-explore.mjs";
import {
  createInvariantRecorder,
  describeStalledPage,
  redact,
} from "./lib/console-verify-invariants.mjs";

function sink() {
  const chunks = [];
  return { write: (chunk) => chunks.push(chunk), text: () => chunks.join("") };
}

function request(method, url) {
  return { method: () => method, url: () => url };
}

describe("console-verify command parsing", () => {
  it("splits a chained argv into steps by each command's arity", () => {
    const argv = ["open", "status", "click", "button", "snapshot", "screenshot", "a.png"];

    expect(parseSteps([...argv, "check-invariants"])).toEqual([
      { command: "open", args: ["status"] },
      { command: "click", args: ["button"] },
      { command: "snapshot", args: [] },
      { command: "screenshot", args: ["a.png"] },
      { command: "check-invariants", args: [] },
    ]);
  });

  it("rejects unknown commands and missing arguments", () => {
    expect(() => parseSteps(["opne", "status"])).toThrow(UsageError);
    expect(() => parseSteps(["open"])).toThrow(/open needs <feature>/);
    expect(() => parseSteps(["fill", "input"])).toThrow(/fill needs <selector> <value>/);
  });

  it("keeps quoted selectors together on a session line", () => {
    expect(tokenizeLine(`click 'role=button[name="Load posture"]'`)).toEqual([
      "click",
      'role=button[name="Load posture"]',
    ]);
    expect(tokenizeLine(`fill "input[name=q]" "two words"`)).toEqual([
      "fill",
      "input[name=q]",
      "two words",
    ]);
    expect(() => tokenizeLine(`click 'open`)).toThrow(/unterminated quote/);
  });

  it("exits 2 with usage and never starts a browser for a bad command line", async () => {
    const stdout = sink();
    const stderr = sink();
    const startSession = () => {
      throw new Error("a usage error must not start a session");
    };

    expect(await runCli(["bogus"], { stdout, stderr, startSession })).toBe(2);
    expect(await runCli([], { stdout, stderr, startSession })).toBe(2);
    expect(await runCli(["explore", "--seed", "x"], { stdout, stderr, startSession })).toBe(2);
    expect(await runCli(["explore", "--nope"], { stdout, stderr, startSession })).toBe(2);
    expect(stderr.text()).toContain("Usage:");
  });

  it.each([
    ["file", "./console-verify.mjs", (link) => link],
    ["directory", "./", (link) => join(link, "console-verify.mjs")],
  ])(
    "runs when invoked through a symlinked %s",
    (_kind, target, entry) => {
      const scratch = mkdtempSync(join(tmpdir(), "console-verify-link-"));
      try {
        const link = join(scratch, "link.mjs");
        symlinkSync(fileURLToPath(new URL(target, import.meta.url)), link);

        const result = spawnSync(process.execPath, [entry(link), "bogus"], {
          encoding: "utf8",
          timeout: 30_000,
        });

        expect(result.status, result.stderr).toBe(2);
        expect(result.stderr).toContain('unknown command "bogus"');
      } finally {
        rmSync(scratch, { recursive: true, force: true });
      }
    },
    60_000,
  );

  it("treats --help as a step argument, not a request for usage", async () => {
    const calls = [];
    const session = {
      fill: async (...args) => calls.push(args),
      close: async () => {},
    };
    const stdout = sink();

    const code = await runCli(["fill", "input", "--help"], {
      stdout,
      stderr: sink(),
      startSession: async () => session,
    });

    expect(code).toBe(0);
    expect(calls).toEqual([["input", "--help"]]);
    expect(stdout.text()).not.toContain("Usage:");
  });

  it("prints usage for --help in command position without starting a browser", async () => {
    const startSession = () => {
      throw new Error("--help must not start a session");
    };

    for (const argv of [["--help"], ["explore", "--help"], ["session", "--help"]]) {
      const stdout = sink();
      expect(await runCli(argv, { stdout, stderr: sink(), startSession }), argv.join(" ")).toBe(0);
      expect(stdout.text()).toContain("Usage:");
    }
  });

  it("closes the session and exits 1 when a step fails, skipping later steps", async () => {
    const calls = [];
    const session = {
      open: async (id) => calls.push(`open ${id}`),
      click: async () => {
        throw new Error("no such button");
      },
      snapshot: async () => calls.push("snapshot"),
      close: async () => calls.push("close"),
    };
    const stderr = sink();

    const code = await runCli(["open", "status", "click", "nope", "snapshot"], {
      stdout: sink(),
      stderr,
      startSession: async () => session,
    });

    expect(code).toBe(1);
    expect(calls).toEqual(["open status", "close"]);
    expect(stderr.text()).toContain("click: no such button");
  });
});

async function runSession(lines) {
  const opened = [];
  const session = {
    open: async (id) => opened.push(id),
    click: async () => {
      throw new Error("no such button");
    },
    close: async () => {},
  };
  const stderr = sink();
  const code = await runCli(["session"], {
    stdin: Readable.from(lines.map((line) => `${line}\n`)),
    stdout: sink(),
    stderr,
    startSession: async () => session,
  });
  return { code, opened, stderr: stderr.text() };
}

describe("console-verify session exit codes", () => {
  it.each([
    ["an unknown command", "bogus", 'unknown command "bogus"'],
    ["a missing argument", "open", "open needs <feature>"],
    ["an unterminated quote", "click 'oops", "unterminated quote"],
  ])("exits 2 for %s and still runs later lines", async (_name, line, problem) => {
    const result = await runSession([line, "open status"]);

    expect(result.code).toBe(2);
    expect(result.opened).toEqual(["status"]);
    expect(result.stderr).toContain(`console-verify: ${problem}`);
  });

  it("exits 1 when a step fails and every line is well formed", async () => {
    const result = await runSession(["click nope", "open status"]);

    expect(result.code).toBe(1);
    expect(result.stderr).toContain("FAIL click: no such button");
  });

  it.each([
    ["before", ["bogus", "click nope"]],
    ["after", ["click nope", "bogus"]],
  ])("exits 2 with the usage error %s a failed step", async (_order, lines) => {
    expect((await runSession(lines)).code).toBe(2);
  });
});

describe("console-verify invariants", () => {
  it("redacts bearer headers, token values, JWTs, and query strings", () => {
    const redacted = redact(
      "Authorization: Bearer abc.def-123 password=hunter2 " +
        "GET http://127.0.0.1:1/eshu-api/api/v0/x?token=s3cr3t " +
        "eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl",
    );

    for (const secret of ["abc.def-123", "hunter2", "s3cr3t", "eyJhbGciOi"]) {
      expect(redacted).not.toContain(secret);
    }
    expect(redacted).toContain("/eshu-api/api/v0/x?[redacted]");
  });

  it("records console errors, page errors, and HTTP 5xx, and ignores the rest", () => {
    const page = new EventEmitter();
    const recorder = createInvariantRecorder();
    recorder.attach(page);
    recorder.setFeature("status");

    page.emit("console", { type: () => "warning", text: () => "just a warning" });
    page.emit("console", { type: () => "error", text: () => "boom Bearer abc123" });
    page.emit("pageerror", new Error("uncaught"));
    for (const status of [200, 404, 503]) {
      page.emit("response", {
        status: () => status,
        url: () => "http://127.0.0.1:1/eshu-api/api/v0/x?scope=private",
        request: () => request("GET", ""),
      });
    }

    expect(recorder.violations()).toEqual([
      { kind: "console-error", feature: "status", detail: "boom Bearer [redacted]" },
      { kind: "page-error", feature: "status", detail: "uncaught" },
      { kind: "http-5xx", feature: "status", detail: "503 GET /eshu-api/api/v0/x" },
    ]);
  });

  it("does not report settled while a request is still in flight", async () => {
    const page = new EventEmitter();
    const recorder = createInvariantRecorder();
    recorder.attach(page);
    const pending = request("GET", "http://127.0.0.1:1/slow");
    page.emit("request", pending);

    expect(await recorder.settle({ quietMs: 10, timeoutMs: 60 })).toBe(false);
    page.emit("requestfinished", pending);
    expect(await recorder.settle({ quietMs: 10, timeoutMs: 500 })).toBe(true);
  });
});

describe("console-verify stalled page report", () => {
  const url = () => "http://127.0.0.1:1/cloud?token=s3cr3t";

  it("reports the URL, the pill, pending requests, and errors, redacted", async () => {
    const page = Object.assign(new EventEmitter(), {
      url,
      evaluate: async () => ({ className: "source-pill src-error", text: "Bearer abc123" }),
    });
    const recorder = createInvariantRecorder();
    recorder.attach(page);
    page.emit("pageerror", new Error("boot blew up"));
    for (let n = 0; n < 17; n += 1) page.emit("request", request("GET", `http://h/r${n}?q=1`));

    const report = await describeStalledPage(page, recorder);

    expect(report).toContain("url: http://127.0.0.1:1/cloud?[redacted]\n");
    expect(report).toContain('source pill: class="source-pill src-error" text="Bearer [redacted]"');
    expect(report).toContain("pending requests: GET /r0, GET /r1,");
    expect(report).toContain("(+2 more)");
    expect(report).toContain("[page-error] (no feature): boot blew up");
  });

  it.each([
    ["absent", async () => null, "source pill: absent"],
    ["unreadable", async () => Promise.reject(new Error("page crashed")), "(page crashed)"],
    ["silent", () => new Promise(() => {}), "(no answer in 20 ms)"],
  ])("says so when the pill is %s", async (_name, evaluate, expected) => {
    const page = { url, evaluate };

    const report = await describeStalledPage(page, createInvariantRecorder(), { readMs: 20 });

    expect(report).toContain(expected);
    expect(report).toContain("pending requests: none");
    expect(report).toContain("console and page errors: none");
  });
});

const fakeFeatures = ["a", "b", "c"].map((id) => ({
  id,
  interactions: [
    { action: "click", target: `#${id}-go`, purpose: "go" },
    { action: "fill", target: `#${id}-q`, value: "x", purpose: "filter" },
  ],
}));

function fakeDriver({ failOnCheck = Infinity, actionable = () => true } = {}) {
  const calls = [];
  let checks = 0;
  let shown;
  return {
    calls,
    open: async (id) => {
      shown = id;
      calls.push(`open ${id}`);
    },
    showing: async () => shown,
    interact: async (step) => calls.push(`${step.action} ${step.target}`),
    isActionable: async (step) => actionable(step),
    history: async (direction) => calls.push(direction),
    checkInvariants: async () => {
      checks += 1;
      if (checks >= failOnCheck) throw new Error("seeded violation");
    },
  };
}

// A driver with browser history. A "#<id>-..." target belongs to feature <id>;
// links maps a target to the page that clicking it navigates to.
function historyDriver({ links = {}, landing } = {}) {
  const pages = [];
  let at = -1;
  const navigate = (id) => {
    pages.splice(at + 1, Infinity, id);
    at += 1;
  };
  const log = [];
  return {
    log,
    open: async (id) => {
      log.push({ kind: "open" });
      navigate(id);
    },
    showing: async () => pages[at],
    interact: async ({ target }) => {
      log.push({ kind: "interact", target, page: pages[at] });
      if (links[target] !== undefined) navigate(links[target]);
    },
    isActionable: async () => true,
    history: async (direction) => {
      at = Math.min(Math.max(at + (direction === "back" ? -1 : 1), 0), pages.length - 1);
      // landing stands for a history entry that is on no mapped route.
      if (landing !== undefined) pages[at] = landing;
      log.push({ kind: direction });
    },
    checkInvariants: async () => {},
  };
}

// Interactions applied to a page that is not the targeted feature's page.
const misapplied = (log) =>
  log.filter((e) => e.kind === "interact" && !e.target.startsWith(`#${e.page}-`));

const followedByInteraction = (log, kind) =>
  log.some((e, at) => e.kind === kind && log[at + 1]?.kind === "interact");

describe("console-verify explore", () => {
  it("replays the same traversal for the same seed and differs across seeds", async () => {
    const run = async (seed) => {
      const driver = fakeDriver();
      await explore(driver, fakeFeatures, { seed, steps: 40 });
      return driver.calls;
    };

    expect(await run(7)).toEqual(await run(7));
    expect(await run(7)).not.toEqual(await run(8));
    expect(createRandom(1)()).toBe(createRandom(1)());
  });

  it("opens every feature and runs each interaction in order before walking", async () => {
    const driver = fakeDriver();

    const summary = await explore(driver, fakeFeatures, { seed: 3, steps: 0 });

    for (const { id } of fakeFeatures) {
      const at = driver.calls.indexOf(`open ${id}`);
      expect(driver.calls.slice(at, at + 3)).toEqual([
        `open ${id}`,
        `click #${id}-go`,
        `fill #${id}-q`,
      ]);
    }
    expect(summary).toMatchObject({ seed: 3, opened: 3, interactions: 6, skipped: 0 });
  });

  it("fails the sweep when a mapped interaction target is not on the page", async () => {
    const driver = fakeDriver({ actionable: (step) => step.target !== "#b-q" });

    await expect(explore(driver, fakeFeatures, { seed: 3, steps: 0 })).rejects.toThrow(
      /b: fill #b-q is not actionable/,
    );
  });

  it("skips, rather than fails, a walk step whose target is not actionable", async () => {
    let asked = 0;
    // The six sweep interactions succeed; every target is covered afterwards.
    const driver = fakeDriver({ actionable: () => (asked += 1) <= 6 });

    const summary = await explore(driver, fakeFeatures, { seed: 11, steps: 50 });

    expect(summary.interactions).toBe(6);
    expect(summary.skipped).toBeGreaterThan(0);
  });

  it("counts each feature once in opened, however often the walk reopens it", async () => {
    const driver = fakeDriver();

    const summary = await explore(driver, fakeFeatures, { seed: 11, steps: 200 });

    expect(driver.calls.filter((call) => call.startsWith("open ")).length).toBeGreaterThan(3);
    expect(summary.opened).toBe(3);
  });

  it("walks open, interaction, and history transitions", async () => {
    const driver = fakeDriver();

    await explore(driver, fakeFeatures, { seed: 11, steps: 200 });

    expect(driver.calls).toContain("back");
    expect(driver.calls).toContain("forward");
  });

  it("targets the displayed feature after back and forward", async () => {
    const driver = historyDriver();

    await explore(driver, fakeFeatures, { seed: 11, steps: 400 });

    expect(followedByInteraction(driver.log, "back")).toBe(true);
    expect(followedByInteraction(driver.log, "forward")).toBe(true);
    expect(misapplied(driver.log)).toEqual([]);
  });

  it("targets the displayed feature after a click navigates away", async () => {
    // Navigation is each feature's last interaction, as in the committed map.
    const driver = historyDriver({ links: { "#a-q": "b", "#b-q": "c" } });

    await explore(driver, fakeFeatures, { seed: 11, steps: 200 });

    expect(misapplied(driver.log)).toEqual([]);
  });

  it("reopens the current feature when the page is on no explored feature", async () => {
    const driver = historyDriver({ landing: "elsewhere" });

    await explore(driver, fakeFeatures, { seed: 11, steps: 400 });

    // Every interaction that comes after a move off the map needs a reopen first.
    expect(driver.log.some((e) => e.kind === "back")).toBe(true);
    expect(followedByInteraction(driver.log, "back")).toBe(false);
    expect(misapplied(driver.log)).toEqual([]);
  });

  it("stops on the first violation and prints the seed and trace to replay it", async () => {
    const driver = fakeDriver({ failOnCheck: 4 });

    await expect(explore(driver, fakeFeatures, { seed: 99, steps: 50 })).rejects.toThrow(
      /seeded violation[\s\S]*--seed 99 --steps 50\nlast transitions:[\s\S]*open /,
    );
  });

  it("repeats the --feature filter in the replay line of a filtered run", async () => {
    const session = {
      ...fakeDriver({ failOnCheck: 1 }),
      features: fakeFeatures,
      close: async () => {},
    };
    const stderr = sink();

    const code = await runCli(
      ["explore", "--seed", "99", "--steps", "0", "--feature", "c", "--feature", "a"],
      { stdout: sink(), stderr, startSession: async () => session },
    );

    expect(code).toBe(1);
    expect(stderr.text()).toContain(
      "replay with: explore --seed 99 --steps 0 --feature c --feature a\n",
    );
  });
});
