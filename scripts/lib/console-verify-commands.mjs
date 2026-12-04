// Command grammar for scripts/console-verify.mjs. Pure: no browser, no server.

/** A command line the CLI cannot run; the CLI exits 2 and prints usage. */
export class UsageError extends Error {}

const STEP_ARGS = Object.freeze({
  open: ["<feature>"],
  click: ["<selector>"],
  fill: ["<selector>", "<value>"],
  select: ["<selector>", "<value>"],
  snapshot: [],
  screenshot: ["<path>"],
  "check-invariants": [],
});

export const USAGE = `Usage: node scripts/console-verify.mjs <command>...

Commands run in order in one browser session against the mocked Console:
  open <feature>             load a feature's entry path and check its map invariants
  click <selector>           click the first match of a Playwright selector
  fill <selector> <value>    type into the first match
  select <selector> <value>  choose an option by value
  snapshot                   print the accessibility snapshot of the capture target
  screenshot <path>          save a .png or .jpg of the capture target
  check-invariants           fail on any console error, page error, or HTTP 5xx so far

Other modes (alone on the command line):
  list                       print the feature ids and entry paths
  session                    read one command per line from stdin
  explore [--seed N] [--steps N] [--feature ID]...
                             seeded traversal of feature-map routes and filters

Exit codes: 0 ok, 1 a step or invariant failed, 2 usage error. A session reads
past a malformed line and then exits 2.`;

export function parseSteps(argv) {
  const steps = [];
  for (let at = 0; at < argv.length; ) {
    const command = argv[at];
    if (!Object.hasOwn(STEP_ARGS, command)) {
      throw new UsageError(`unknown command "${command}"`);
    }
    const names = STEP_ARGS[command];
    const args = argv.slice(at + 1, at + 1 + names.length);
    if (args.length !== names.length) {
      throw new UsageError(`${command} needs ${names.join(" ")}`);
    }
    steps.push({ command, args });
    at += 1 + names.length;
  }
  return steps;
}

/** Split a session line on whitespace, keeping single- or double-quoted text. */
export function tokenizeLine(line) {
  const tokens = [];
  let current;
  let quote;
  for (const char of line) {
    if (quote !== undefined) {
      if (char === quote) quote = undefined;
      else current += char;
    } else if (char === "'" || char === '"') {
      // A quote inside a token (role=button[name="x"]) is part of the selector.
      if (current === undefined) {
        quote = char;
        current = "";
      } else {
        current += char;
      }
    } else if (/\s/.test(char)) {
      if (current !== undefined) tokens.push(current);
      current = undefined;
    } else {
      current = (current ?? "") + char;
    }
  }
  if (quote !== undefined) throw new UsageError("unterminated quote");
  if (current !== undefined) tokens.push(current);
  return tokens;
}

function integerOption(name, value) {
  const parsed = Number(value);
  if (!/^\d+$/.test(value ?? "") || !Number.isSafeInteger(parsed)) {
    throw new UsageError(`${name} needs a non-negative integer`);
  }
  return parsed;
}

export function parseExploreOptions(argv) {
  const options = { seed: undefined, steps: 100, features: [] };
  for (let at = 0; at < argv.length; at += 2) {
    const [name, value] = [argv[at], argv[at + 1]];
    if (name === "--seed") options.seed = integerOption(name, value);
    else if (name === "--steps") options.steps = integerOption(name, value);
    else if (name === "--feature" && value !== undefined) options.features.push(value);
    else throw new UsageError(`unknown or incomplete explore option "${name}"`);
  }
  return options;
}

/** Run one parsed step against a session, writing any result to out. */
export async function runStep(session, { command, args }, out) {
  try {
    if (command === "check-invariants") {
      out.write(`${await session.checkInvariants()}\n`);
      return;
    }
    if (command === "snapshot") {
      out.write(`${await session.snapshot()}\n`);
      return;
    }
    await session[command](...args);
    out.write(`ok: ${[command, ...args].join(" ")}\n`);
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    throw new Error(`${command}: ${message}`);
  }
}
