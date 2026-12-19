// AskPage.tsx — the Ask Eshu console surface.
//
// Fronts POST /api/v0/ask: the user asks in plain language, the backend runs
// the agentic loop over the code-to-cloud graph, and the page renders an
// evidence-backed answer. Streaming (SSE) is the default so reasoning steps
// appear live; it falls back to a synchronous request and supports cancel. The
// page leads with the truth label and evidence, stays useful when narration is
// off (evidence-only), and presents the disabled/scoped/demo states cleanly.
import { Sparkles } from "lucide-react";
import { useRef, useState } from "react";
import { useSearchParams } from "react-router";

import {
  askEshu,
  askNarrationStatus,
  type AskAnswer,
  type AskError,
  type AskFormat,
  type AskNarrationProbe,
  type AskTraceStep,
} from "../api/askEshu";
import { AnswerView } from "../components/ask/AnswerView";
import { AskInput } from "../components/ask/AskInput";
import { ReasoningTrace } from "../components/ask/ReasoningTrace";
import { AskErrorView, DemoState, DisabledState } from "../components/ask/states";
import { Badge } from "../components/atoms";
import type { SourceState } from "../components/SourceControls";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import { useAsyncResource } from "../hooks/useAsyncResource";
import { useFocusWhen, useUnmountCleanup } from "../hooks/usePageLifecycle";
import { useTransientFlag } from "../hooks/useTransientFlag";
import "./askPage.css";

type Phase = "idle" | "streaming" | "done" | "error";

const FORMAT_STORAGE_KEY = "eshu.ask.format";

const DEFAULT_PROBE: AskNarrationProbe = {
  state: "available",
  reason: "",
  providerConfigured: true,
};

// Generic example prompts. They intentionally use placeholder service names so
// no customer or workspace identity is baked into the console.
const SUGGESTIONS: readonly string[] = [
  "Which services import the shared client library, and what version ranges are pinned?",
  "What's the most severe vulnerability reaching production right now?",
  "Show dead code I can safely delete",
  "Draw the dependency path for the checkout service",
];

/** The Ask Eshu page. Rendered only when the source is connected. */
export function AskPage({ source }: { readonly source: SourceState }): React.JSX.Element {
  if (source.mode === "demo") {
    return (
      <div className="page ask-page">
        <AskIntro badge={<Badge tone="neutral">Demo mode</Badge>} />
        <DemoState />
      </div>
    );
  }
  return <AskLive source={source} />;
}

function AskLive({ source }: { readonly source: SourceState }): React.JSX.Element {
  // ?q= lets Home (and shared links) hand a question straight to Ask.
  const [searchParams] = useSearchParams();
  const initialQuestion = searchParams.get("q")?.trim() ?? "";
  const autoAskedRef = useRef(false);
  const [question, setQuestion] = useState(initialQuestion);
  const [format, setFormat] = useState<AskFormat>(loadFormat);
  const [phase, setPhase] = useState<Phase>("idle");
  const [traces, setTraces] = useState<readonly AskTraceStep[]>([]);
  const [answer, setAnswer] = useState<AskAnswer | null>(null);
  const [error, setError] = useState<AskError | null>(null);
  const [invalid, triggerInvalid, clearInvalid] = useTransientFlag(1600);
  const abortRef = useRef<AbortController | null>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);

  // Capability probe decides disabled vs evidence-only presentation. Retain the
  // last resolved probe while a new source's probe is in flight so switching
  // away from a disabled source does not briefly flash the askable input.
  const probeResource = useAsyncResource(
    () => askNarrationStatus({ baseUrl: source.base, apiKey: source.key }),
    [source.base, source.key],
    {
      enabled: true,
      fallbackError: "",
      onSuccess: (result) => {
        // Ask a ?q= question once on arrival, only when Ask can answer it.
        if (
          initialQuestion.length > 0 &&
          !autoAskedRef.current &&
          result.state !== "disabled" &&
          result.providerConfigured
        ) {
          autoAskedRef.current = true;
          submit(initialQuestion);
        }
      },
    },
  );
  const probe = probeResource.data ?? DEFAULT_PROBE;

  // Abort any in-flight stream on unmount.
  useUnmountCleanup(() => {
    abortRef.current?.abort();
  });

  // Move focus to the answer heading when a run completes.
  useFocusWhen(headingRef, phase === "done" && answer !== null);

  function handleFormatChange(next: AskFormat): void {
    setFormat(next);
    try {
      localStorage.setItem(FORMAT_STORAGE_KEY, next);
    } catch {
      // Storage can be unavailable (private mode); the selection is still applied.
    }
  }

  function handleQuestionChange(next: string): void {
    if (invalid && next.trim().length > 0) {
      clearInvalid();
    }
    setQuestion(next);
  }

  function submit(override?: string): void {
    const next = (typeof override === "string" ? override : question).trim();
    if (next.length === 0) {
      triggerInvalid();
      return;
    }
    clearInvalid();
    if (typeof override === "string") {
      setQuestion(override);
    }
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    // Ignore callbacks from a superseded run: starting a new question (or
    // unmounting) aborts the previous run, whose late onAbort/onError must not
    // clobber the current run's state.
    const current = (): boolean => abortRef.current === controller;
    setTraces([]);
    setAnswer(null);
    setError(null);
    setPhase("streaming");
    askEshu({
      connection: { baseUrl: source.base, apiKey: source.key },
      question: next,
      format,
      stream: true,
      signal: controller.signal,
      onTrace: (step) => {
        if (current()) {
          setTraces((prev) => [...prev, step]);
        }
      },
      onAnswer: (value) => {
        if (current()) {
          setAnswer(value);
        }
      },
      onError: (value) => {
        if (current()) {
          setError(value);
          setPhase("error");
        }
      },
      onDone: () => {
        if (current()) {
          setPhase((prev) => (prev === "error" ? "error" : "done"));
        }
      },
      onAbort: () => {
        if (current()) {
          setPhase("idle");
        }
      },
    });
  }

  function cancel(): void {
    abortRef.current?.abort();
    // Abandon the cancelled run entirely so a stale partial trace or answer is
    // never left on screen after the user explicitly stops.
    setTraces([]);
    setAnswer(null);
    setError(null);
    setPhase("idle");
  }

  // Show the disabled state when governance disabled narration, or when the ask
  // provider adapter was never built (provider_configured=false) — in the latter
  // case POST /api/v0/ask always 503s, so an askable input would always fail.
  if (probe.state === "disabled" || !probe.providerConfigured) {
    return (
      <div className="page ask-page">
        <AskIntro badge={<Badge tone="neutral">Disabled</Badge>} />
        <DisabledState reason={probe.state === "disabled" ? probe.reason : ""} />
      </div>
    );
  }

  const streaming = phase === "streaming";
  const narrationUnavailable = probe.state === "unavailable";
  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "ask-mode",
      kicker: "Answer mode",
      value: narrationUnavailable ? "Trace only" : "Narrated",
      sub: narrationUnavailable
        ? "structured artifacts without prose"
        : "streaming graph reasoning",
      tone: narrationUnavailable ? "ember" : "teal",
    },
    {
      id: "ask-format",
      kicker: "Output format",
      value: format,
      sub: "selected response format",
      tone: "violet",
    },
    {
      id: "ask-steps",
      kicker: "Reasoning steps",
      value:
        (phase === "idle" && !answer) || (phase === "error" && traces.length === 0)
          ? "—"
          : traces.length,
      sub: streaming
        ? "live trace in progress"
        : phase === "error" && traces.length === 0
          ? "run failed before tracing"
          : answer
            ? "steps recorded for answer"
            : "ask a question to trace",
      tone: traces.length > 0 ? "teal" : "neutral",
    },
    {
      id: "ask-status",
      kicker: "Run status",
      value: streaming ? "Running" : phase === "error" ? "Failed" : answer ? "Answered" : "Ready",
      sub:
        phase === "error" && error
          ? error.state
          : answer
            ? "evidence packet ready"
            : "waiting for question",
      tone: phase === "error" ? "crit" : streaming ? "ember" : answer ? "teal" : "neutral",
    },
  ];

  return (
    <div className="page ask-page">
      <AskIntro
        badge={
          narrationUnavailable ? (
            <Badge tone="ember">Narration off</Badge>
          ) : (
            <Badge tone="teal">Narration live</Badge>
          )
        }
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Ask Eshu posture" tiles={postureTiles} />
      </div>

      {narrationUnavailable ? (
        <div className="prov-banner ask-evidence-banner">
          <Sparkles aria-hidden size={14} /> Narration is off on this deployment — answers are{" "}
          <strong>evidence-only</strong> right now. You&apos;ll get the reasoning trace, artifacts
          and evidence, but no written prose.
        </div>
      ) : null}

      <AskInput
        format={format}
        invalid={invalid}
        onCancel={cancel}
        onFormatChange={handleFormatChange}
        onQuestionChange={handleQuestionChange}
        onSubmit={() => submit()}
        question={question}
        streaming={streaming}
      />

      {phase === "idle" && !answer ? (
        <div className="ask-suggest">
          <span className="ask-suggest-label">Try</span>
          {SUGGESTIONS.map((suggestion) => (
            <button
              className="suggest-chip"
              key={suggestion}
              onClick={() => submit(suggestion)}
              type="button"
            >
              <Sparkles aria-hidden size={13} /> {suggestion}
            </button>
          ))}
        </div>
      ) : null}

      {traces.length > 0 || streaming ? (
        <div className="mt">
          <ReasoningTrace steps={traces} streaming={streaming} />
        </div>
      ) : null}

      {phase === "error" && error ? (
        <div className="mt">
          <AskErrorView error={error} onRetry={() => submit()} />
        </div>
      ) : null}

      {answer ? (
        <div className="mt">
          <AnswerView answer={answer} headingRef={headingRef} />
        </div>
      ) : null}
    </div>
  );
}

function AskIntro({ badge }: { readonly badge?: React.ReactNode }): React.JSX.Element {
  return (
    <StudioHeader
      eyebrow="DISCOVERY · ASK"
      title="Ask Eshu"
      badge={badge}
      description={
        <>
          Ask a question about your stack in plain language. Eshu runs an agentic loop over the
          code-to-cloud graph and returns an <strong>evidence-backed</strong> answer — prose, a
          diagram, or an exported artifact. Every answer leads with a confidence label and the steps
          it took.
        </>
      }
    />
  );
}

function loadFormat(): AskFormat {
  try {
    const stored = localStorage.getItem(FORMAT_STORAGE_KEY);
    if (stored && isFormat(stored)) {
      return stored;
    }
  } catch {
    // Ignore storage access failures; default to auto.
  }
  return "auto";
}

function isFormat(value: string): value is AskFormat {
  return ["auto", "markdown", "mermaid", "json", "yaml", "csv"].includes(value);
}
