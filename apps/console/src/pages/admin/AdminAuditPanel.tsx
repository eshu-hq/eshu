// pages/admin/AdminAuditPanel.tsx
// Audit panel: renders governance audit events and KPI summary tiles. The
// backend audit routes are GLOBAL shared-operator only, so a tenant admin
// receives HTTP 403 (provenance "forbidden", rendered as an operator-scope
// note referencing #3717 rather than an error).
import { useMemo, useState } from "react";

import { fmt, dash } from "./adminFormat";
import { loadAuditEvents, loadAuditSummary } from "../../api/adminConsole";
import type {
  AuditEventItem,
  AuditSummaryData,
  AdminAuditProvenance,
} from "../../api/adminConsole";
import type { EshuApiClient } from "../../api/client";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { fmt as fmtCount } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

const OPERATOR_SCOPE_NOTE = "Global operator audit — not available for tenant admins (#3717).";
const DEFAULT_AUDIT_LIMIT = 25;

type DecisionFilter = "all" | "allowed" | "denied";

function SummaryView({ summary }: { readonly summary: AuditSummaryData }): React.JSX.Element {
  return (
    <div className="grid g-4 admin-audit-tiles" role="region" aria-label="Audit summary">
      <StatTile
        label="Total events"
        value={fmtCount(summary.total ?? 0)}
        color="var(--blue)"
        sub={`last ${fmt(summary.last_occurred_at)}`}
      />
      <StatTile
        label="Allowed"
        value={fmtCount(summary.allowed ?? 0)}
        color="var(--teal)"
        sub="permitted actions"
      />
      <StatTile
        label="Denied"
        value={fmtCount(summary.denied ?? 0)}
        color="var(--crit)"
        sub="blocked or rejected"
      />
      <StatTile
        label="Unavailable"
        value={fmtCount(summary.unavailable ?? 0)}
        color="var(--muted)"
        sub="indeterminate"
      />
    </div>
  );
}

function decisionTone(decision: string | undefined): "teal" | "crit" | "neutral" {
  const norm = (decision ?? "").toLowerCase();
  if (norm === "allow" || norm === "allowed") return "teal";
  if (norm === "deny" || norm === "denied") return "crit";
  return "neutral";
}

export function AdminAuditPanel({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [decisionFilter, setDecisionFilter] = useState<DecisionFilter>("all");
  const [query, setQuery] = useState("");
  const [showAll, setShowAll] = useState(false);

  const res = useAsyncResource(
    async () => {
      const [eventsRes, summaryRes] = await Promise.all([
        loadAuditEvents(client!),
        loadAuditSummary(client!),
      ]);
      return { eventsRes, summaryRes };
    },
    [client],
    {
      enabled: Boolean(client),
      initialLoading: Boolean(client),
      resetDataOnReload: true,
      fallbackError: "Audit unavailable from this source.",
    },
  );

  const loading = Boolean(client) && res.loading && res.data === null;
  const eventsProv: AdminAuditProvenance = !client
    ? "unavailable"
    : res.error
      ? "unavailable"
      : (res.data?.eventsRes.provenance ?? "unavailable");
  const summaryProv: AdminAuditProvenance = !client
    ? "unavailable"
    : res.error
      ? "unavailable"
      : (res.data?.summaryRes.provenance ?? "unavailable");
  const events = useMemo(() => res.data?.eventsRes.events ?? [], [res.data]);
  const summary = res.data?.summaryRes.summary ?? null;
  const eventKeys = useMemo(() => auditEventKeys(events), [events]);

  const keyedEvents = useMemo(
    () => events.map((ev, i) => ({ ev, key: eventKeys[i] })),
    [events, eventKeys],
  );

  const counts = useMemo(() => {
    let allowed = 0;
    let denied = 0;
    for (const ev of events) {
      const d = (ev.decision ?? "").toLowerCase();
      if (d === "allow" || d === "allowed") allowed += 1;
      else if (d === "deny" || d === "denied") denied += 1;
    }
    return { allowed, denied };
  }, [events]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return keyedEvents.filter(({ ev }) => {
      const d = (ev.decision ?? "").toLowerCase();
      if (decisionFilter === "allowed" && d !== "allow" && d !== "allowed") return false;
      if (decisionFilter === "denied" && d !== "deny" && d !== "denied") return false;
      if (needle === "") return true;
      return `${ev.event_type ?? ""} ${ev.decision ?? ""} ${ev.reason_code ?? ""} ${ev.actor_class ?? ""} ${ev.scope_class ?? ""}`
        .toLowerCase()
        .includes(needle);
    });
  }, [decisionFilter, keyedEvents, query]);

  const visible = showAll ? filtered : filtered.slice(0, DEFAULT_AUDIT_LIMIT);

  if (loading) {
    return (
      <Panel title="Audit">
        <p className="empty-note">Loading audit…</p>
      </Panel>
    );
  }

  // Forbidden on either route -> render the operator-scope note, not an error.
  if (eventsProv === "forbidden" || summaryProv === "forbidden") {
    return (
      <Panel title="Audit">
        <p className="empty-note" role="status">
          {OPERATOR_SCOPE_NOTE}
        </p>
      </Panel>
    );
  }

  if (eventsProv === "unavailable" && summaryProv === "unavailable") {
    return (
      <Panel title="Audit">
        <p className="unavailable-note">Audit unavailable from this source.</p>
      </Panel>
    );
  }

  return (
    <Panel
      title="Audit"
      sub={events.length > 0 ? `${filtered.length} of ${events.length} loaded events` : undefined}
      action={
        filtered.length > DEFAULT_AUDIT_LIMIT ? (
          <button className="btn-ghost" onClick={() => setShowAll((v) => !v)} type="button">
            {showAll ? `Show top ${DEFAULT_AUDIT_LIMIT}` : `Show all (${filtered.length})`}
          </button>
        ) : null
      }
    >
      {summaryProv === "unavailable" ? (
        <p className="unavailable-note">Audit summary unavailable from this source.</p>
      ) : summary ? (
        <SummaryView summary={summary} />
      ) : null}

      {eventsProv === "unavailable" ? (
        <p className="unavailable-note">Audit events unavailable from this source.</p>
      ) : events.length === 0 ? (
        <p className="empty-note">No audit events found.</p>
      ) : (
        <>
          <div className="admin-toolbar">
            <div
              className="admin-filter-pills"
              role="group"
              aria-label="Filter audit events by decision"
            >
              {(
                [
                  ["all", `All (${events.length})`],
                  ["allowed", `Allowed (${counts.allowed})`],
                  ["denied", `Denied (${counts.denied})`],
                ] as const
              ).map(([id, label]) => (
                <button
                  key={id}
                  type="button"
                  aria-pressed={decisionFilter === id}
                  className={`admin-pill${decisionFilter === id ? " active" : ""}`}
                  onClick={() => setDecisionFilter(id)}
                >
                  {label}
                </button>
              ))}
            </div>
            <div className="searchbox compact">
              <input
                aria-label="Filter audit events"
                placeholder="Filter event, reason, actor…"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
          </div>
          <div className="table-scroll" role="region" aria-label="Audit events table" tabIndex={0}>
            <table className="data-table" aria-label="Audit events">
              <thead>
                <tr>
                  <th>Event type</th>
                  <th>Decision</th>
                  <th>Reason</th>
                  <th>Actor class</th>
                  <th>Scope class</th>
                  <th>Occurred</th>
                </tr>
              </thead>
              <tbody>
                {visible.map(({ ev, key }) => (
                  <tr key={key}>
                    <td className="mono">{dash(ev.event_type)}</td>
                    <td>
                      <Badge tone={decisionTone(ev.decision)}>{dash(ev.decision)}</Badge>
                    </td>
                    <td className="mono">{dash(ev.reason_code)}</td>
                    <td>{dash(ev.actor_class)}</td>
                    <td>{dash(ev.scope_class)}</td>
                    <td>{fmt(ev.occurred_at)}</td>
                  </tr>
                ))}
                {visible.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="empty">
                      No audit events match this filter.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        </>
      )}
    </Panel>
  );
}

export function auditEventKeys(events: readonly AuditEventItem[]): readonly string[] {
  const occurrences = new Map<string, number>();
  return events.map((event) => {
    const fingerprint = auditEventFingerprint(event);
    const occurrence = occurrences.get(fingerprint) ?? 0;
    occurrences.set(fingerprint, occurrence + 1);
    return `${fingerprint}\u0000${occurrence}`;
  });
}

function auditEventFingerprint(event: AuditEventItem): string {
  return [
    event.correlation_id ?? "",
    event.event_type ?? "",
    event.decision ?? "",
    event.reason_code ?? "",
    event.actor_class ?? "",
    event.scope_class ?? "",
    event.occurred_at ?? "",
    event.service_principal_id ?? "",
  ].join("\u0000");
}
