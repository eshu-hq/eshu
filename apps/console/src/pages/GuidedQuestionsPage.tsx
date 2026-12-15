// pages/GuidedQuestionsPage.tsx
// Guided questions -- the live counterpart to the console's demo_fixture
// "Prospect demo" mode (see console/demoModel.ts). This surface fetches the
// deterministic query playbook catalog from the LIVE
// GET /api/v0/query-playbooks API, lets an operator run a playbook against
// declared inputs via POST /api/v0/query-playbooks/resolve, and renders the
// resolved bounded tool calls plus the response's truth envelope. It never
// hardcodes a playbook: whatever the live catalog returns is what renders
// (issue #4745 authors the catalog entries; this component is generic).
//
// Distinct from demo mode by design (issue #4746): demo mode ships fixtures
// only and has no playbook engine to run, so it renders an explanatory state
// and never calls the API client -- mirroring AskPage's demo treatment.
import { useMemo, useRef, useState, type FormEvent } from "react";

import type { EshuApiClient } from "../api/client";
import {
  listPlaybooks,
  resolvePlaybook,
  type PlaybookCatalogPage,
  type PlaybookFailureMode,
  type QueryPlaybook,
  type ResolvedCall,
  type ResolvedPlaybook,
} from "../api/queryPlaybooks";
import { Badge, FreshDot, Panel, TruthChip } from "../components/atoms";
import type { SourceState } from "../components/SourceControls";
import { uiFresh, uiTruth } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import { useFocusWhen, useUnmountCleanup } from "../hooks/usePageLifecycle";
import "./guidedQuestionsPage.css";
import "./liveInventory.css";

const UNAVAILABLE_CATALOG: PlaybookCatalogPage = {
  playbooks: [],
  versions: [],
  count: 0,
  truth: null,
  provenance: "unavailable",
  truncated: false,
};

export function GuidedQuestionsPage({
  client,
  source,
}: {
  readonly client?: EshuApiClient;
  readonly source: SourceState;
}): React.JSX.Element {
  if (source.mode === "demo") {
    return (
      <div className="page">
        <Intro />
        <Panel className="mt">
          <div className="empty">
            <strong>Guided questions need a live connection.</strong>
            <p>
              Guided questions run playbooks against the live query-playbooks API. The prospect demo
              ships fixtures only, so there is no live catalog to run here. Connect to a live Eshu
              API with a shared or admin token from the data-source menu to run guided questions.
            </p>
          </div>
        </Panel>
      </div>
    );
  }
  return <GuidedQuestionsLive client={client} />;
}

function Intro(): React.JSX.Element {
  return (
    <div className="page-intro">
      <h2>Guided Questions</h2>
      <p>
        Pick a guided question from the live playbook catalog, supply its declared inputs, and run
        it against the live API. Every run renders the ordered bounded tool calls the resolver
        produced, their expected truth class, and the response&apos;s truth envelope -- live
        provenance, not a fixture.
      </p>
    </div>
  );
}

function GuidedQuestionsLive({ client }: { readonly client?: EshuApiClient }): React.JSX.Element {
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [searchQuery, setSearchQuery] = useState("");
  const [selectedFamily, setSelectedFamily] = useState<string>("all");

  const catalogRes = useAsyncResource(
    async () => {
      if (!client) return { client, page: UNAVAILABLE_CATALOG };
      return { client, page: await listPlaybooks(client) };
    },
    [client],
    {
      enabled: Boolean(client),
      initialLoading: Boolean(client),
      fallbackError: "Guided questions catalog unavailable",
    },
  );

  const catalog: PlaybookCatalogPage | null = !client
    ? UNAVAILABLE_CATALOG
    : catalogRes.data?.client === client
      ? catalogRes.data.page
      : catalogRes.error
        ? UNAVAILABLE_CATALOG
        : null;

  const families = useMemo(() => {
    if (!catalog) return [];
    const counts = new Map<string, number>();
    for (const playbook of catalog.playbooks) {
      const key = playbook.promptFamily.trim() || "general";
      counts.set(key, (counts.get(key) ?? 0) + 1);
    }
    return Array.from(counts.entries()).sort(([a], [b]) => a.localeCompare(b));
  }, [catalog]);

  const activeFamily =
    selectedFamily === "all" || families.some(([family]) => family === selectedFamily)
      ? selectedFamily
      : "all";

  const visiblePlaybooks = useMemo(() => {
    if (!catalog) return [];
    const needle = searchQuery.trim().toLowerCase();
    return catalog.playbooks.filter((playbook) => {
      const familyKey = playbook.promptFamily.trim() || "general";
      if (activeFamily !== "all" && familyKey !== activeFamily) return false;
      if (!needle) return true;
      const haystack = [
        playbook.name,
        playbook.description,
        playbook.promptFamily,
        playbook.id,
        ...playbook.requiredInputs.map((input) => input.name),
      ]
        .join(" ")
        .toLowerCase();
      return haystack.includes(needle);
    });
  }, [catalog, activeFamily, searchQuery]);

  return (
    <div className="page">
      <Intro />

      {catalog === null ? (
        <div className="conn-state compact mt">
          <div aria-hidden className="conn-spinner" />
          <p>Loading guided questions…</p>
        </div>
      ) : catalog.provenance === "unavailable" ? (
        <p className="empty mt">Guided questions catalog unavailable from this source.</p>
      ) : catalog.playbooks.length === 0 ? (
        <p className="empty mt">No guided questions are available from this source yet.</p>
      ) : (
        <>
          {catalog.truncated ? (
            <p className="empty mt" role="status">
              Showing the first {catalog.playbooks.length} guided questions; the catalog was
              truncated.
            </p>
          ) : null}

          <div className="gq-toolbar mt">
            <div className="gq-toolbar-top">
              <input
                aria-label="Filter guided questions"
                className="popover-input gq-search-input"
                onChange={(event) => setSearchQuery(event.target.value)}
                placeholder="Filter playbooks by name, family, or input…"
                type="search"
                value={searchQuery}
              />
              <span className="gq-count mono">
                {visiblePlaybooks.length} of {catalog.playbooks.length} playbooks
              </span>
            </div>
            {families.length > 1 ? (
              <div aria-label="Filter by prompt family" className="gq-family-pills" role="group">
                <button
                  aria-pressed={activeFamily === "all"}
                  className={`gq-pill${activeFamily === "all" ? " active" : ""}`}
                  onClick={() => setSelectedFamily("all")}
                  type="button"
                >
                  <span>All</span>
                  <span className="gq-pill-count">{catalog.playbooks.length}</span>
                </button>
                {families.map(([family, count]) => (
                  <button
                    aria-pressed={activeFamily === family}
                    className={`gq-pill${activeFamily === family ? " active" : ""}`}
                    key={family}
                    onClick={() => setSelectedFamily(family)}
                    type="button"
                  >
                    <span>{family}</span>
                    <span className="gq-pill-count">{count}</span>
                  </button>
                ))}
              </div>
            ) : null}
          </div>

          {visiblePlaybooks.length === 0 ? (
            <p className="empty mt">No guided questions match the current filter.</p>
          ) : (
            <ul aria-label="Guided questions" className="gq-grid mt">
              {visiblePlaybooks.map((playbook) => (
                <PlaybookCard
                  client={client}
                  key={playbook.id}
                  onToggle={() =>
                    setSelectedId((current) => (current === playbook.id ? null : playbook.id))
                  }
                  playbook={playbook}
                  selected={selectedId === playbook.id}
                />
              ))}
            </ul>
          )}
        </>
      )}
    </div>
  );
}

function PlaybookCard({
  client,
  onToggle,
  playbook,
  selected,
}: {
  readonly client: EshuApiClient | undefined;
  readonly onToggle: () => void;
  readonly playbook: QueryPlaybook;
  readonly selected: boolean;
}): React.JSX.Element {
  return (
    <li className={`gq-card${selected ? " is-expanded" : ""}`}>
      <div className="gq-card-head">
        <h3>{playbook.name}</h3>
        {playbook.promptFamily ? <Badge tone="violet">{playbook.promptFamily}</Badge> : null}
      </div>
      {playbook.description ? <p className="gq-card-desc">{playbook.description}</p> : null}
      <div className="gq-card-foot">
        <p className="gq-inputs mono">
          {playbook.requiredInputs.length === 0
            ? "no inputs required"
            : playbook.requiredInputs
                .map((input) => (input.required ? `${input.name} *` : input.name))
                .join(", ")}
        </p>
        <button
          aria-expanded={selected}
          className="btn-ghost active gq-run-btn"
          onClick={onToggle}
          type="button"
        >
          {selected ? "Hide" : "Run"}
        </button>
      </div>
      {selected ? <PlaybookRunner client={client} playbook={playbook} /> : null}
    </li>
  );
}

type RunPhase = "idle" | "resolving" | "resolved" | "error";

function PlaybookRunner({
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
  const mountedRef = useRef(true);
  useUnmountCleanup(() => {
    mountedRef.current = false;
  });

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
