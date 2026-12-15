import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AskPage } from "./AskPage";
import type { SourceState } from "../components/SourceControls";

function connectedSource(overrides: Partial<SourceState> = {}): SourceState {
  return {
    base: "https://eshu.example/api/",
    key: "shared",
    mode: "private",
    status: "connected",
    msg: "",
    ...overrides,
  };
}

function probeResponse(state: string, reason = "", providerConfigured = true): Response {
  return new Response(
    JSON.stringify({
      data: { state, reason, provider_configured: providerConfigured },
      error: null,
      truth: null,
    }),
    {
      status: 200,
      headers: { "Content-Type": "application/json" },
    },
  );
}

function sseResponse(chunks: readonly string[]): Response {
  const encoder = new TextEncoder();
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk));
      }
      controller.close();
    },
  });
  return new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream" } });
}

function stubFetch(handler: (url: string, init?: RequestInit) => Response): void {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) =>
      handler(urlFromRequestInfo(input), init),
    ),
  );
}

// urlFromRequestInfo normalizes the heterogeneous fetch input (string | Request
// | URL) to a URL string for the test handler. Request bodies and headers are
// not relevant to these tests, only the URL.
function urlFromRequestInfo(input: RequestInfo | URL): string {
  if (typeof input === "string") return input;
  if (input instanceof URL) return input.toString();
  return input.url;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("AskPage", () => {
  it("streams reasoning steps and renders the evidence-backed answer", async () => {
    stubFetch((url) => {
      if (url.includes("/status/answer-narration")) {
        return probeResponse("available");
      }
      return sseResponse([
        'event: trace\ndata: {"tool":"resolve_entity","supported":true,"truth_class":"deterministic"}\n\n',
        'event: answer\ndata: {"answer_prose":"Checkout auth validates the session.","truth_class":"derived","limitations":["telemetry is 5h stale"],"partial":true}\n\n',
        "event: done\ndata: {}\n\n",
      ]);
    });

    render(
      <MemoryRouter>
        <AskPage source={connectedSource()} />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("Ask Eshu a question"), {
      target: { value: "How does checkout auth work?" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Ask Eshu" }));

    expect(await screen.findByText("Checkout auth validates the session.")).toBeInTheDocument();
    expect(screen.getByText("resolve_entity")).toBeInTheDocument();
    expect(screen.getByText("This answer is partial.")).toBeInTheDocument();
    expect(screen.getByText("telemetry is 5h stale")).toBeInTheDocument();
    // The truth badge leads the answer.
    expect(screen.getByText("Derived")).toBeInTheDocument();
  });

  it("renders the disabled state when narration is disabled and hides the input", async () => {
    stubFetch((url) => {
      if (url.includes("/status/answer-narration")) {
        return probeResponse("disabled", "ESHU_ASK_ENABLED is unset");
      }
      throw new Error("ask should not be called when disabled");
    });

    render(
      <MemoryRouter>
        <AskPage source={connectedSource()} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Ask Eshu is turned off")).toBeInTheDocument();
    expect(screen.getByText("ESHU_ASK_ENABLED is unset")).toBeInTheDocument();
    expect(screen.queryByLabelText("Ask Eshu a question")).not.toBeInTheDocument();
  });

  it("shows the disabled state when the ask provider is not configured", async () => {
    stubFetch((url) => {
      if (url.includes("/status/answer-narration")) {
        return probeResponse("unavailable", "no provider", false);
      }
      throw new Error("ask should not be called when the provider is missing");
    });

    render(
      <MemoryRouter>
        <AskPage source={connectedSource()} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Ask Eshu is turned off")).toBeInTheDocument();
    expect(screen.queryByLabelText("Ask Eshu a question")).not.toBeInTheDocument();
  });

  it("shows the evidence-only banner when narration is unavailable", async () => {
    stubFetch((url) => {
      if (url.includes("/status/answer-narration")) {
        return probeResponse("unavailable", "no provider profile");
      }
      return sseResponse(["event: done\ndata: {}\n\n"]);
    });

    render(
      <MemoryRouter>
        <AskPage source={connectedSource()} />
      </MemoryRouter>,
    );

    expect(await screen.findByText(/evidence-only/i)).toBeInTheDocument();
    // Asking is still possible in this mode.
    expect(screen.getByLabelText("Ask Eshu a question")).toBeInTheDocument();
  });

  it("surfaces a scoped-token (403) error cleanly", async () => {
    stubFetch((url) => {
      if (url.includes("/status/answer-narration")) {
        return probeResponse("available");
      }
      return new Response("forbidden", { status: 403 });
    });

    render(
      <MemoryRouter>
        <AskPage source={connectedSource()} />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("Ask Eshu a question"), {
      target: { value: "anything" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Ask Eshu" }));

    expect(await screen.findByText("This token can't ask")).toBeInTheDocument();
  });

  it("explains that demo mode has no live engine", () => {
    render(
      <MemoryRouter>
        <AskPage source={connectedSource({ mode: "demo", key: "" })} />
      </MemoryRouter>,
    );

    expect(screen.getByText("Ask Eshu needs a live connection")).toBeInTheDocument();
    expect(screen.queryByLabelText("Ask Eshu a question")).not.toBeInTheDocument();
  });

  it("validates that a question is required before asking", async () => {
    stubFetch((url) => {
      if (url.includes("/status/answer-narration")) {
        return probeResponse("available");
      }
      throw new Error("ask should not be called for an empty question");
    });

    render(
      <MemoryRouter>
        <AskPage source={connectedSource()} />
      </MemoryRouter>,
    );

    await screen.findByLabelText("Ask Eshu a question");
    fireEvent.click(screen.getByRole("button", { name: "Ask Eshu" }));
    expect(await screen.findByText("Type a question first.")).toBeInTheDocument();
  });

  it("retains the disabled state while a new source probe is in flight", async () => {
    let resolveSecond: ((value: Response) => void) | undefined;
    let probeCalls = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const url = urlFromRequestInfo(input);
        if (!url.includes("/status/answer-narration")) {
          throw new Error("ask should not be called while disabled");
        }
        probeCalls += 1;
        if (probeCalls === 1) {
          return Promise.resolve(probeResponse("disabled", "ESHU_ASK_ENABLED is unset"));
        }
        return new Promise<Response>((resolve) => {
          resolveSecond = resolve;
        });
      }),
    );

    const view = render(
      <MemoryRouter>
        <AskPage source={connectedSource({ base: "https://one.example/api/" })} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Ask Eshu is turned off")).toBeInTheDocument();

    // Switching sources must not flash the askable input while the new probe is pending.
    view.rerender(
      <MemoryRouter>
        <AskPage source={connectedSource({ base: "https://two.example/api/" })} />
      </MemoryRouter>,
    );
    expect(screen.getByText("Ask Eshu is turned off")).toBeInTheDocument();
    expect(screen.queryByLabelText("Ask Eshu a question")).not.toBeInTheDocument();

    resolveSecond?.(probeResponse("available"));
    expect(await screen.findByLabelText("Ask Eshu a question")).toBeInTheDocument();
  });
});
