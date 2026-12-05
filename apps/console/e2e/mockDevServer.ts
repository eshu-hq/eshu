// mockDevServer.ts - Vite lifecycle for the mock-API page runners.
//
// Each run takes its own free port and treats the server as ready only when its
// own child prints the local URL. A fixed port plus "any HTTP 200" let a run
// drive another checkout's dev server after this checkout's Vite had exited.

import { spawn } from "node:child_process";
import { createServer } from "node:net";
import { resolve } from "node:path";
import {
  liveE2EDevServerArgs,
  startDevServerWithSpawner,
  type LiveE2EDevServer,
} from "./liveE2EDevServer.ts";

type SpawnVite = (repoRoot: string, port: number) => LiveE2EDevServer["process"];

function findFreePort(): Promise<number> {
  return new Promise((resolvePromise, rejectPromise) => {
    const probe = createServer();
    probe.once("error", rejectPromise);
    probe.listen(0, "127.0.0.1", () => {
      const address = probe.address();
      if (address === null || typeof address === "string") {
        rejectPromise(new Error("could not reserve a dev server port"));
        return;
      }
      probe.close(() => resolvePromise(address.port));
    });
  });
}

// mockDevServerEnv is the Vite child environment. CI turns colour on even for
// pipes, and the escape codes split the "Local:" URL the readiness check reads.
export function mockDevServerEnv(base: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  return { ...base, NO_COLOR: "1", FORCE_COLOR: "0" };
}

const spawnVite: SpawnVite = (repoRoot, port) =>
  spawn(
    process.execPath,
    [resolve(repoRoot, "node_modules", "vite", "bin", "vite.js"), ...liveE2EDevServerArgs(port)],
    {
      cwd: repoRoot,
      env: mockDevServerEnv(process.env),
      stdio: ["ignore", "pipe", "pipe"],
    },
  );

// startMockDevServer starts this checkout's console on a free port. The port is
// released before Vite binds it; --strictPort turns a lost race into an error.
export async function startMockDevServer(
  repoRoot: string,
  spawnProcess: SpawnVite = spawnVite,
): Promise<LiveE2EDevServer> {
  const port = await findFreePort();
  return startDevServerWithSpawner(() => spawnProcess(repoRoot, port));
}
