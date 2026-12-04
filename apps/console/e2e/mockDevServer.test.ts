import { EventEmitter } from "node:events";
import { createServer, type Server } from "node:http";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { LiveE2EDevServer } from "./liveE2EDevServer.ts";
import { mockDevServerEnv, startMockDevServer } from "./mockDevServer.ts";

interface FakeChild extends EventEmitter {
  stdout: EventEmitter;
  stderr: EventEmitter;
  exitCode: number | null;
  signalCode: string | null;
  kill: () => boolean;
}

function fakeChild(): FakeChild {
  const child = new EventEmitter() as FakeChild;
  child.stdout = new EventEmitter();
  child.stderr = new EventEmitter();
  child.exitCode = null;
  child.signalCode = null;
  child.kill = () => true;
  return child;
}

const asProcess = (child: FakeChild): LiveE2EDevServer["process"] =>
  child as unknown as LiveE2EDevServer["process"];

describe("startMockDevServer", () => {
  let foreign: Server | undefined;

  afterEach(async () => {
    vi.restoreAllMocks();
    await new Promise<void>((resolve) => (foreign ? foreign.close(() => resolve()) : resolve()));
    foreign = undefined;
  });

  it("rejects when its own child dies, even if another server answers on the port", async () => {
    const started = startMockDevServer("/repo", (_root, port) => {
      const child = fakeChild();
      foreign = createServer((_request, response) => response.end("another checkout"));
      foreign.listen(port, "127.0.0.1", () => {
        setTimeout(() => {
          child.exitCode = 1;
          child.emit("exit", 1);
        }, 20);
      });
      return asProcess(child);
    });

    await expect(started).rejects.toThrow("exited early with code 1");
  });

  it("uses a free port and the URL its own child reports", async () => {
    vi.spyOn(process.stdout, "write").mockImplementation(() => true);
    let requested = 0;

    const server = await startMockDevServer("/repo", (_root, port) => {
      requested = port;
      const child = fakeChild();
      setTimeout(() => {
        child.stdout.emit("data", Buffer.from(`  Local:   http://127.0.0.1:${port}/\n`));
      }, 5);
      return asProcess(child);
    });

    expect(requested).toBeGreaterThan(0);
    expect(requested).not.toBe(5190);
    expect(server.baseUrl).toBe(`http://127.0.0.1:${requested}`);
  });

  it("turns colour off, whatever the CI environment asks for", () => {
    // With colour on, escape codes split the "Local:" URL and readiness never
    // matches, so the run times out on a server that is up.
    expect(mockDevServerEnv({ CI: "true", FORCE_COLOR: "1" })).toMatchObject({
      CI: "true",
      FORCE_COLOR: "0",
      NO_COLOR: "1",
    });
  });
});
