// authE2EAdminCli.ts — host-side wrappers around `eshu admin
// reset-initial-credential` and `eshu admin reopen-setup` for the browser-auth
// E2E (#12776, epic #12773). Both commands talk straight to the stack's
// Postgres (ESHU_POSTGRES_DSN), like authE2ECredential.ts's initial-credential
// read, and print the same one-time credential block.
//
// The reopen guard ESHU_AUTH_SETUP_REOPEN is read from the CLI's OWN process
// environment (go/cmd/eshu/admin_reopen_setup.go), not by the API. buildAdminCliEnv
// therefore always starts from a copy of the caller's environment with that
// variable REMOVED, and only adds it back for the one call that must prove the
// opt-in works — so an ESHU_AUTH_SETUP_REOPEN=true inherited from a developer
// shell or CI can never turn a "fails closed" proof into a false pass.
import { execFile } from "node:child_process";
import { promisify } from "node:util";

import {
  parseCredentialFields,
  resolveEshuCommand,
  type InitialCredential,
} from "./authE2ECredential.ts";

const execFileAsync = promisify(execFile);

const reopenEnvName = "ESHU_AUTH_SETUP_REOPEN";
const prebuiltTimeoutMs = 15_000;
const goRunTimeoutMs = 60_000;

export interface AdminCliConfig {
  readonly eshuBinary: string;
  readonly repoGoDir: string;
  readonly postgresDSN: string;
  readonly authSecretEncKey: string;
}

export interface AdminCliResult {
  readonly exitCode: number;
  readonly stdout: string;
  readonly stderr: string;
}

// buildAdminCliEnv returns the child environment for one admin CLI call: the
// base environment minus ESHU_AUTH_SETUP_REOPEN, plus the stack DSN and
// data-encryption key, plus ESHU_AUTH_SETUP_REOPEN=true only when allowReopen.
export function buildAdminCliEnv(
  base: NodeJS.ProcessEnv,
  options: {
    readonly postgresDSN: string;
    readonly authSecretEncKey: string;
    readonly allowReopen: boolean;
  },
): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...base };
  delete env[reopenEnvName];
  env.ESHU_POSTGRES_DSN = options.postgresDSN;
  env.ESHU_AUTH_SECRET_ENC_KEY = options.authSecretEncKey;
  if (options.allowReopen) {
    env[reopenEnvName] = "true";
  }
  return env;
}

export function resetCredentialArgs(username: string): string[] {
  return ["admin", "reset-initial-credential", "--username", username];
}

export function reopenSetupArgs(confirm: boolean): string[] {
  return confirm ? ["admin", "reopen-setup", "--confirm"] : ["admin", "reopen-setup"];
}

// runAdminCli runs one admin subcommand and returns its exit code and output
// WITHOUT throwing on a non-zero exit, so fail-closed proofs can assert the
// refusal. A timeout or spawn failure still throws: that is a harness fault,
// not a CLI answer.
export async function runAdminCli(
  config: AdminCliConfig,
  args: readonly string[],
  allowReopen: boolean,
): Promise<AdminCliResult> {
  const command = resolveEshuCommand(config.eshuBinary, config.repoGoDir, args);
  const timeout = config.eshuBinary.trim() === "" ? goRunTimeoutMs : prebuiltTimeoutMs;
  try {
    const { stdout, stderr } = await execFileAsync(command.file, command.args, {
      env: buildAdminCliEnv(process.env, {
        postgresDSN: config.postgresDSN,
        authSecretEncKey: config.authSecretEncKey,
        allowReopen,
      }),
      timeout,
    });
    return { exitCode: 0, stdout, stderr };
  } catch (error) {
    const failure = error as {
      code?: unknown;
      killed?: unknown;
      stdout?: unknown;
      stderr?: unknown;
    };
    if (failure.killed === true || typeof failure.code !== "number") {
      throw new Error(
        `eshu ${args.slice(0, 2).join(" ")} did not finish (timeout or spawn failure): ${error instanceof Error ? error.message : String(error)}`,
      );
    }
    return {
      exitCode: failure.code,
      stdout: String(failure.stdout ?? ""),
      stderr: String(failure.stderr ?? ""),
    };
  }
}

// assertReopenDenied proves a reopen attempt failed closed: non-zero exit with
// the policy refusal in its output, and none of the success banner.
export function assertReopenDenied(result: AdminCliResult, label: string): string {
  const combined = `${result.stdout}\n${result.stderr}`;
  if (result.exitCode === 0) {
    throw new Error(`${label}: eshu admin reopen-setup unexpectedly succeeded`);
  }
  if (combined.includes("first-run setup reopened")) {
    throw new Error(`${label}: refusal output still carries the reopen success banner`);
  }
  if (!combined.includes("reopening first-run setup")) {
    throw new Error(
      `${label}: non-zero exit (${result.exitCode}) but no reopen policy refusal in its output`,
    );
  }
  return `${label}: refused (exit ${result.exitCode})`;
}

// assertReopenSucceeded proves the explicit opt-in path: exit 0 and the
// audited success banner.
export function assertReopenSucceeded(result: AdminCliResult): string {
  if (result.exitCode !== 0) {
    throw new Error(
      `eshu admin reopen-setup with ESHU_AUTH_SETUP_REOPEN=true and --confirm failed (exit ${result.exitCode}): ${result.stderr.trim().slice(0, 300)}`,
    );
  }
  if (!result.stdout.includes("first-run setup reopened")) {
    throw new Error("reopen-setup exited 0 without the audited success banner");
  }
  return "reopen-setup accepted with ESHU_AUTH_SETUP_REOPEN=true and --confirm";
}

// resetInitialCredential regenerates the bootstrap credential for the CURRENT
// super-user login. It rotates that account's password and recovery-code
// factor, so callers MUST use the returned values for any later local login.
// Failure text never echoes stdout, which carries the plaintext credential.
export async function resetInitialCredential(
  config: AdminCliConfig,
  username: string,
): Promise<InitialCredential> {
  const result = await runAdminCli(config, resetCredentialArgs(username), false);
  if (result.exitCode !== 0) {
    throw new Error(
      `eshu admin reset-initial-credential failed (exit ${result.exitCode}): ${result.stderr.trim().slice(0, 300)}`,
    );
  }
  const fields = parseCredentialFields(result.stdout);
  if (!fields.username || !fields.password || !fields.recoveryCode) {
    throw new Error(
      `unable to parse reset-initial-credential output (username=${Boolean(fields.username)}, password=${Boolean(fields.password)}, recoveryCode=${Boolean(fields.recoveryCode)}); stdout omitted because it carries the new credential`,
    );
  }
  return {
    username: fields.username,
    password: fields.password,
    recoveryCode: fields.recoveryCode,
  };
}
