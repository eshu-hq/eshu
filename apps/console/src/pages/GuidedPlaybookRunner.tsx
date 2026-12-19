// pages/GuidedPlaybookRunner.tsx
// Interactive input form and resolved bounded-call renderer extracted from
// GuidedQuestionsPage.tsx to keep each file well below the 500-line cap.
import { useRef, useState, type FormEvent } from "react";

import type { EshuApiClient } from "../api/client";
import {
  resolvePlaybook,
  type PlaybookFailureMode,
  type QueryPlaybook,
  type ResolvedCall,
  type ResolvedPlaybook,
} from "../api/queryPlaybooks";
import { Badge, FreshDot, Panel, TruthChip } from "../components/atoms";
import { uiFresh, uiTruth } from "../console/types";
import { useFocusWhen, useIsMountedRef } from "../hooks/usePageLifecycle";

type RunPhase = "idle" | "resolving" | "resolved" | "error";

export function PlaybookRunner({
  client,
  playbook,
}: {
  readonly client: EshuApiClient | undefined;
  readonly playbook: QueryPlaybook;
}): React.JSX.Element {
  const [values, setValues] = useState<Record<string, string>>({});
  const [validationError, setValidationError] = useState("");
  const [phase, setPhase] = useState<RunPhase>("idle");
  const [error, setError] = useState("");
  const [resolved, setResolved] = useState<ResolvedPlaybook | null>(null);
  const [resolveSeq, setResolveSeq] = useState(0);
  const [truth, setTruth] = useState<{
    level: string;
    freshness: string;
    capability: string;
  } | null>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);
  // Gate the in-flight resolvePlaybook callbacks so collapsing the panel
  // ("Hide") or navigating away mid-request does not set state on an unmounted
  // component.
  const mountedRef = useIsMountedRef();

  useFocusWhen(headingRef, phase === "resolved" && resolved !== null, resolveSeq);

  function run(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (!client) {
      setValidationError("Live Eshu API connection unavailable.");
      return;
    }
    const missing = playbook.requiredInputs.find(
      (input) => input.required && (values[input.name] ?? "").trim().length === 0,
    );
    if (missing) {
      setValidationError(`${missing.name} is required.`);
      return;
    }
    setValidationError("");
    setPhase("resolving");
    setError("");
    const inputs: Record<string, string> = {};
    for (const input of playbook.requiredInputs) {
      const value = (values[input.name] ?? "").trim();
      if (value.length > 0) inputs[input.name] = value;
    }
    void resolvePlaybook(client, { playbookId: playbook.id, inputs })
      .then((resolution) => {
        if (!mountedRef.current) return;
        setResolved(resolution.resolved);
        setTruth(
          resolution.truth
            ? {
                level: resolution.truth.level,
                freshness: resolution.truth.freshness.state,
                capability: resolution.truth.capability,
              }
            : null,
        );
        setResolveSeq((seq) => seq + 1);
        setPhase("resolved");
      })
      .catch((runError: unknown) => {
        if (!mountedRef.current) return;
        setError(runError instanceof Error ? runError.message : "failed to resolve playbook");
        setPhase("error");
      });
  }

  return (
    <div className="gq-runner">
      <form aria-label={`Run ${playbook.name}`} className="gq-runner-form" onSubmit={run}>
        {playbook.requiredInputs.map((input) => (
          <label className="gq-runner-field" key={input.name}>
            <span>
              {input.name}
              {input.required ? " *" : ""}
            </span>
            <input
              aria-label={input.name}
              className="popover-input mono"
              onChange={(event) =>
                setValues((current) => ({ ...current, [input.name]: event.target.value }))
              }
              placeholder={input.description}
              value={values[input.name] ?? ""}
            />
          </label>
        ))}
        <button
          className="btn-ghost active gq-run-btn"
          disabled={phase === "resolving"}
          type="submit"
        >
          {phase === "resolving" ? "Resolving…" : "Resolve"}
        </button>
      </form>

      {validationError ? <p className="src-err mt">{validationError}</p> : null}

      {phase === "error" ? (
        <div className="mt">
          <p className="src-err">{error}</p>
          <button className="btn-ghost" onClick={() => setPhase("idle")} type="button">
            Try again
          </button>
        </div>
      ) : null}

      {phase === "resolved" && resolved ? (
        <ResolvedPlaybookView
          failureModes={playbook.failureModes}
          headingRef={headingRef}
          resolved={resolved}
          truth={truth}
        />
      ) : null}
    </div>
  );
}

function ResolvedPlaybookView({
  failureModes,
  headingRef,
  resolved,
  truth,
}: {
  readonly failureModes: readonly PlaybookFailureMode[];
  readonly headingRef: React.RefObject<HTMLHeadingElement | null>;
  readonly resolved: ResolvedPlaybook;
  readonly truth: { level: string; freshness: string; capability: string } | null;
}): React.JSX.Element {
  return (
    <Panel className="mt">
      <div className="gq-resolved-head">
        <h3 ref={headingRef} tabIndex={-1}>
          Resolved plan
        </h3>
        {truth ? (
          <div className="gq-resolved-meta">
            <span className="mono">{truth.capability}</span>
            <TruthChip level={uiTruth(truth.level)} />
            <FreshDot state={uiFresh(truth.freshness)} />
          </div>
        ) : null}
      </div>

      <ol aria-label="Resolved bounded calls" className="evidence-card-list mt">
        {resolved.calls.map((call) => (
          <ResolvedCallItem call={call} key={call.stepId} />
        ))}
      </ol>

      {failureModes.length > 0 ? (
        <dl className="surface-dl mt">
          {failureModes.map((mode) => (
            <div key={mode.condition}>
              <dt>{mode.condition}</dt>
              <dd>
                {mode.meaning} -- fallback: <span className="mono">{mode.fallback}</span>
              </dd>
            </div>
          ))}
        </dl>
      ) : null}
    </Panel>
  );
}

function ResolvedCallItem({ call }: { readonly call: ResolvedCall }): React.JSX.Element {
  const argEntries = Object.entries(call.arguments);
  return (
    <li className="evidence-card">
      <div className="gq-call-head">
        <span className="mono">{call.tool}</span>
        <Badge tone="teal">{call.expectedTruth}</Badge>
      </div>
      <p>{call.evidenceExpected}</p>
      {argEntries.length > 0 ? (
        <p className="mono">
          {argEntries.map(([key, value]) => `${key}=${String(value)}`).join(", ")}
        </p>
      ) : null}
      {call.drilldowns.length > 0 ? (
        <p>
          Drilldowns:{" "}
          {call.drilldowns.map((drilldown) => (
            <span className="mono" key={drilldown.tool} title={drilldown.reason}>
              {drilldown.tool}{" "}
            </span>
          ))}
        </p>
      ) : null}
    </li>
  );
}
