// Console verification CLI: drive a real browser against the mocked Console by
// feature id from specs/console-feature-map.v1.yaml. See apps/console/README.md.

import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";

import {
  parseExploreOptions,
  parseSteps,
  runStep,
  tokenizeLine,
  USAGE,
  UsageError,
} from "./lib/console-verify-commands.mjs";
import { explore } from "./lib/console-verify-explore.mjs";
import { listFeatures, startSession as startLiveSession } from "./lib/console-verify-session.mjs";

const message = (error) => (error instanceof Error ? error.message : String(error));

async function runSessionLines(session, { stdin, stdout, stderr }) {
  let failed = false;
  for await (const line of createInterface({ input: stdin, crlfDelay: Infinity })) {
    try {
      for (const step of parseSteps(tokenizeLine(line))) await runStep(session, step, stdout);
    } catch (error) {
      // Keep the session alive so the caller can inspect the page after a failure.
      failed = true;
      stderr.write(`FAIL ${message(error)}\n`);
    }
  }
  return failed ? 1 : 0;
}

async function runExplore(session, options, stdout) {
  const unknown = options.features.filter((id) => !session.features.some((f) => f.id === id));
  if (unknown.length > 0) throw new Error(`unknown feature(s): ${unknown.join(", ")}`);
  const features =
    options.features.length === 0
      ? session.features
      : session.features.filter((feature) => options.features.includes(feature.id));
  const seed = options.seed ?? Date.now() % 1_000_000_000;
  stdout.write(`explore: seed=${seed} steps=${options.steps} features=${features.length}\n`);
  const summary = await explore(session, features, { seed, steps: options.steps });
  stdout.write(
    `explore: ok seed=${seed} opened=${summary.opened} interactions=${summary.interactions} ` +
      `history=${summary.history} skipped=${summary.skipped}\n`,
  );
}

function parseCommandLine(argv) {
  const [mode, ...rest] = argv;
  if (mode === undefined) throw new UsageError("no command given");
  if (mode === "explore") return { mode, options: parseExploreOptions(rest) };
  if (mode === "list" || mode === "session") {
    if (rest.length > 0) throw new UsageError(`${mode} takes no arguments`);
    return { mode };
  }
  return { mode: "steps", steps: parseSteps(argv) };
}

/**
 * Run the CLI and return its exit code. startSession and prepare exist for the
 * harness tests: prepare runs against the live session before the first step.
 */
export async function runCli(
  argv,
  {
    stdin = process.stdin,
    stdout = process.stdout,
    stderr = process.stderr,
    startSession = startLiveSession,
    prepare = async () => {},
  } = {},
) {
  if (argv.includes("--help")) {
    stdout.write(`${USAGE}\n`);
    return 0;
  }
  let session;
  try {
    const command = parseCommandLine(argv);
    if (command.mode === "list") {
      for (const { id, entry } of await listFeatures()) stdout.write(`${id}\t${entry}\n`);
      return 0;
    }
    session = await startSession();
    await prepare(session);
    if (command.mode === "session") {
      return await runSessionLines(session, { stdin, stdout, stderr });
    }
    if (command.mode === "explore") await runExplore(session, command.options, stdout);
    else for (const step of command.steps) await runStep(session, step, stdout);
    return 0;
  } catch (error) {
    if (error instanceof UsageError) {
      stderr.write(`console-verify: ${error.message}\n\n${USAGE}\n`);
      return 2;
    }
    stderr.write(`FAIL ${message(error)}\n`);
    return 1;
  } finally {
    await session?.close();
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  process.exitCode = await runCli(process.argv.slice(2));
}
