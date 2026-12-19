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
import { useMemo, useState } from "react";

import { PlaybookRunner } from "./GuidedPlaybookRunner";
import type { EshuApiClient } from "../api/client";
import { listPlaybooks, type PlaybookCatalogPage, type QueryPlaybook } from "../api/queryPlaybooks";
import { Badge, Panel } from "../components/atoms";
import type { SourceState } from "../components/SourceControls";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import { useAsyncResource } from "../hooks/useAsyncResource";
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
        <Intro badge={<Badge tone="neutral">Demo mode</Badge>} />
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

function Intro({ badge }: { readonly badge?: React.ReactNode }): React.JSX.Element {
  return (
    <StudioHeader
      eyebrow="DISCOVERY · PLAYBOOKS"
      title="Guided Questions"
      badge={badge}
      description="Pick a guided question from the live playbook catalog, supply its declared inputs, and run it against the live API. Every run renders the ordered bounded tool calls the resolver produced, their expected truth class, and the response's truth envelope — live provenance, not a fixture."
    />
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

  const isLoading = catalog === null;
  const isUnavailable = catalog !== null && catalog.provenance === "unavailable";
  const isLive = catalog !== null && catalog.provenance !== "unavailable";
  const selectedPlaybook = isLive
    ? (catalog.playbooks.find((item) => item.id === selectedId) ?? null)
    : null;

  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "gq-playbooks",
      kicker: "Playbooks",
      value: isLive ? catalog.playbooks.length : "—",
      sub: isLoading
        ? "loading catalog"
        : isUnavailable
          ? "API not available"
          : catalog.truncated
            ? "truncated catalog window"
            : "live playbook catalog",
      tone: isUnavailable ? "crit" : isLive && catalog.playbooks.length > 0 ? "teal" : "neutral",
    },
    {
      id: "gq-families",
      kicker: "Prompt families",
      value: isLive ? families.length : "—",
      sub: isLive ? "topic groups available" : isUnavailable ? "API not available" : "loading",
      tone: isLive && families.length > 0 ? "violet" : "neutral",
    },
    {
      id: "gq-visible",
      kicker: "Matching filter",
      value: isLive ? visiblePlaybooks.length : "—",
      sub: isLive
        ? activeFamily === "all" && searchQuery.trim().length === 0
          ? "all playbooks shown"
          : "narrowed by active filter"
        : isUnavailable
          ? "API not available"
          : "loading",
      tone:
        isLive && (activeFamily !== "all" || searchQuery.trim().length > 0) ? "ember" : "neutral",
    },
    {
      id: "gq-active",
      kicker: "Active runner",
      value: selectedPlaybook ? "Open" : "None",
      sub: selectedPlaybook ? "runner expanded below" : "select Run on any playbook",
      tone: selectedPlaybook ? "teal" : "neutral",
    },
  ];

  const headerBadge = isLoading ? (
    <Badge tone="neutral">Loading</Badge>
  ) : isUnavailable ? (
    <Badge tone="crit">Unavailable</Badge>
  ) : (
    <Badge tone="teal">{catalog.playbooks.length} live</Badge>
  );

  return (
    <div className="page">
      <Intro badge={headerBadge} />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Guided questions posture" tiles={postureTiles} />
      </div>

      {isLoading ? (
        <div className="conn-state compact mt">
          <div aria-hidden className="conn-spinner" />
          <p>Loading guided questions…</p>
        </div>
      ) : isUnavailable ? (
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
