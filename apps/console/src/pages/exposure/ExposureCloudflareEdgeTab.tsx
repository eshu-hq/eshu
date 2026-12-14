// pages/exposure/ExposureCloudflareEdgeTab.tsx
// Tab 4 (Cloudflare Edge): zero-useEffect workbench wired to
// GET /api/v0/security/edge/cloudflare (#12795).

import { useState, type FormEvent } from "react";

import { ExposureCloudflareEdgeFilters, type EdgeDraft } from "./ExposureCloudflareEdgeFilters";
import {
  ExposureCloudflareEdgeInspector,
  type SelectedEdgeItem,
} from "./ExposureCloudflareEdgeInspector";
import {
  bypassStateTone,
  CLOUDFLARE_SECTION_OPTIONS,
  parseCloudflareSection,
  parseNonNegativeOffset,
  parseOptionalBoolFilter,
  parsePositiveLimit,
} from "./exposureTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadCloudflareEdgePage,
  type CloudflareEdgeSection,
  type CloudflareResourceRefRow,
} from "../../api/exposureWorkbench";
import { Badge, Panel, StatTile, TruthChip } from "../../components/atoms";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ExposureCloudflareEdgeTabProps {
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

function draftFromParams(params: URLSearchParams): EdgeDraft {
  return {
    accountId: params.get("account_id") ?? "",
    limit: parsePositiveLimit(params.get("limit"), 25, 100),
    originBypassRisk: parseOptionalBoolFilter(params.get("origin_bypass_risk")),
    originBypassState: params.get("origin_bypass_state") ?? "",
    proxied: parseOptionalBoolFilter(params.get("proxied")),
    query: params.get("q") ?? "",
    section: parseCloudflareSection(params.get("section")),
  };
}

export function ExposureCloudflareEdgeTab({
  client,
  searchParams,
  setSearchParams,
}: ExposureCloudflareEdgeTabProps): React.JSX.Element {
  const canLoad = client !== undefined;
  const applied = draftFromParams(searchParams);
  const offset = parseNonNegativeOffset(searchParams.get("offset"));
  const filterSig = [
    applied.section,
    applied.accountId,
    applied.originBypassState,
    applied.proxied,
    applied.originBypassRisk,
    applied.query,
    String(applied.limit),
  ].join("|");

  const [prevSig, setPrevSig] = useState(filterSig);
  const [draft, setDraft] = useState<EdgeDraft>(() => applied);
  const [retryNonce, setRetryNonce] = useState(0);
  const [selected, setSelected] = useState<SelectedEdgeItem | null>(null);

  if (prevSig !== filterSig) {
    setPrevSig(filterSig);
    setDraft(applied);
    setSelected(null);
  }

  const res = useAsyncResource(
    (signal) =>
      loadCloudflareEdgePage(
        client!,
        {
          accountId: applied.accountId || undefined,
          limit: applied.limit,
          offset,
          originBypassRisk:
            applied.originBypassRisk === "" ? undefined : applied.originBypassRisk === "true",
          originBypassState: applied.originBypassState || undefined,
          proxied: applied.proxied === "" ? undefined : applied.proxied === "true",
          query: applied.query || undefined,
          section: applied.section,
        },
        { signal },
      ),
    [client, filterSig, offset, retryNonce],
    {
      enabled: canLoad,
      fallbackError: "Failed to load Cloudflare edge posture.",
      initialLoading: canLoad,
    },
  );

  function commitParams(nextDraft: EdgeDraft, nextOffset: number): void {
    const next = new URLSearchParams(searchParams);
    next.set("tab", "edge");
    const setOrDel = (key: string, val: string): void => {
      const trimmed = val.trim();
      if (trimmed) next.set(key, trimmed);
      else next.delete(key);
    };
    if (nextDraft.section !== "all") next.set("section", nextDraft.section);
    else next.delete("section");
    setOrDel("account_id", nextDraft.accountId);
    setOrDel("origin_bypass_state", nextDraft.originBypassState);
    setOrDel("proxied", nextDraft.proxied);
    setOrDel("origin_bypass_risk", nextDraft.originBypassRisk);
    setOrDel("q", nextDraft.query);
    if (nextDraft.limit !== 25) next.set("limit", String(nextDraft.limit));
    else next.delete("limit");
    if (nextOffset > 0) next.set("offset", String(nextOffset));
    else next.delete("offset");
    setSearchParams(next, { replace: true });
  }

  function handleApply(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    commitParams(draft, 0);
  }

  function handleReset(): void {
    const cleared: EdgeDraft = {
      accountId: "",
      limit: 25,
      originBypassRisk: "",
      originBypassState: "",
      proxied: "",
      query: "",
      section: "all",
    };
    setDraft(cleared);
    commitParams(cleared, 0);
  }

  const data = res.data?.data ?? null;
  const summary = data?.summary ?? null;
  const activeSectionKey = applied.section === "all" ? "dns_records" : applied.section;
  const activePageInfo = data?.sectionPagination[activeSectionKey];
  const canNext = Boolean(
    (activePageInfo?.truncated && activePageInfo.nextOffset !== null) ||
    (data?.truncated && data.nextOffset !== null),
  );
  const nextPageOffset = activePageInfo?.nextOffset ?? data?.nextOffset ?? null;
  const showSection = (sec: Exclude<CloudflareEdgeSection, "all">): boolean =>
    applied.section === "all" || applied.section === sec;
  const hasActiveFilters = Boolean(
    applied.section !== "all" ||
    applied.accountId ||
    applied.originBypassState ||
    applied.proxied ||
    applied.originBypassRisk ||
    applied.query ||
    applied.limit !== 25,
  );

  return (
    <div className="exposure-tab-body" data-testid="exposure-edge-tab">
      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      <div className="grid g-4">
        <StatTile
          color="var(--ember)"
          label="DNS records"
          sub={summary ? `${summary.proxiedRecords} proxied` : "edge DNS"}
          value={summary ? summary.totalDnsRecords : "—"}
        />
        <StatTile
          color="var(--crit)"
          label="Origin bypass risks"
          sub={summary ? `${summary.downstreamToxicHosts} toxic hosts` : "exposed origins"}
          value={summary ? summary.originBypassRisks : "—"}
        />
        <StatTile
          color="var(--teal)"
          label="Protected origins"
          sub="Cloudflare-only ingress"
          value={summary ? summary.protectedRecords : "—"}
        />
        <StatTile
          color="var(--blue)"
          label="WAF & Access"
          sub={
            summary
              ? `${summary.zonesCount} zones · ${summary.accessAppsCount} Access apps`
              : "edge controls"
          }
          value={summary ? summary.wafRulesetsCount : "—"}
        />
      </div>

      <div className="row exposure-section-bar">
        <div aria-label="Cloudflare edge section" className="seg" role="group">
          {CLOUDFLARE_SECTION_OPTIONS.map((opt) => (
            <button
              aria-pressed={applied.section === opt.id}
              className={applied.section === opt.id ? "active" : undefined}
              key={opt.id}
              onClick={() => {
                const updated = { ...applied, section: opt.id };
                setDraft(updated);
                commitParams(updated, 0);
              }}
              type="button"
            >
              {opt.label}
            </button>
          ))}
        </div>
        {res.data?.truth ? <TruthChip level={uiTruth(res.data.truth.level)} /> : null}
      </div>

      <ExposureCloudflareEdgeFilters
        draft={draft}
        hasActiveFilters={hasActiveFilters}
        onApply={handleApply}
        onChange={(patch) => setDraft((prev) => ({ ...prev, ...patch }))}
        onReset={handleReset}
      />

      {res.error !== null ? (
        <div className="exposure-error-bar" role="alert">
          <span>{res.error}</span>
          <button className="btn-ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      {res.loading && data === null && res.error === null ? (
        <div className="conn-state compact" role="status">
          <div aria-hidden className="conn-spinner" />
          <p>Loading Cloudflare edge posture…</p>
        </div>
      ) : null}

      <div className={selected ? "exposure-split" : undefined}>
        <div className="exposure-edge-stack">
          {showSection("dns_records") && data ? (
            <div data-testid="exposure-edge-dns-panel">
              <Panel
                className="flush"
                sub="GET /api/v0/security/edge/cloudflare · click a record to inspect origin bypass evidence"
                title={`DNS records (${data.dnsRecords.length})`}
              >
                <div className="table-scroll">
                  <table className="tbl exposure-table">
                    <thead>
                      <tr>
                        <th>Hostname</th>
                        <th>Bypass state</th>
                        <th>Proxy</th>
                        <th>Toxic hosts</th>
                        <th>Origin reason</th>
                      </tr>
                    </thead>
                    <tbody>
                      {data.dnsRecords.map((rec) => {
                        const isSelected =
                          selected?.kind === "dns" && selected.record.uid === rec.uid;
                        return (
                          <tr className={isSelected ? "selected" : undefined} key={rec.uid}>
                            <td className="t-name">
                              <button
                                aria-pressed={isSelected}
                                className="exposure-row-btn"
                                onClick={() =>
                                  setSelected(isSelected ? null : { kind: "dns", record: rec })
                                }
                                type="button"
                              >
                                <span className="mono">{rec.name || rec.resourceId}</span>
                                <span className="t-mut exposure-subcell">{rec.accountId}</span>
                              </button>
                            </td>
                            <td>
                              <Badge
                                tone={bypassStateTone(rec.originBypassState, rec.originBypassRisk)}
                              >
                                {rec.originBypassState || "unknown"}
                              </Badge>
                            </td>
                            <td>
                              <Badge tone={rec.proxied ? "teal" : "warn"}>
                                {rec.proxied ? "proxied" : "direct"}
                              </Badge>
                            </td>
                            <td className="mono">{rec.downstreamToxicHostCount}</td>
                            <td className="t-mut">{rec.originBypassReason || "—"}</td>
                          </tr>
                        );
                      })}
                      {data.dnsRecords.length === 0 ? (
                        <tr>
                          <td className="empty" colSpan={5}>
                            No Cloudflare DNS records matched the active filters.
                          </td>
                        </tr>
                      ) : null}
                    </tbody>
                  </table>
                </div>
              </Panel>
            </div>
          ) : null}

          {showSection("waf_rulesets") && data ? (
            <div data-testid="exposure-edge-waf-panel">
              <Panel
                className="flush"
                sub="Click a WAF ruleset to inspect phase, action counts, and expression fingerprints"
                title={`WAF rulesets (${data.wafRulesets.length})`}
              >
                <div className="table-scroll">
                  <table className="tbl exposure-table">
                    <thead>
                      <tr>
                        <th>Ruleset</th>
                        <th>Zone</th>
                        <th>Phase</th>
                        <th>Rules (enabled / total)</th>
                      </tr>
                    </thead>
                    <tbody>
                      {data.wafRulesets.map((rs) => {
                        const isSelected =
                          selected?.kind === "waf" && selected.ruleset.uid === rs.uid;
                        return (
                          <tr className={isSelected ? "selected" : undefined} key={rs.uid}>
                            <td className="t-name">
                              <button
                                aria-pressed={isSelected}
                                className="exposure-row-btn"
                                onClick={() =>
                                  setSelected(isSelected ? null : { kind: "waf", ruleset: rs })
                                }
                                type="button"
                              >
                                <span className="mono">{rs.name || rs.resourceId}</span>
                                <span className="t-mut exposure-subcell">{rs.accountId}</span>
                              </button>
                            </td>
                            <td className="mono">{rs.zoneName || rs.zoneId || "—"}</td>
                            <td className="mono">{rs.phase || "—"}</td>
                            <td className="mono">
                              {rs.enabledRuleCount ?? 0} / {rs.ruleCount ?? 0}
                            </td>
                          </tr>
                        );
                      })}
                      {data.wafRulesets.length === 0 ? (
                        <tr>
                          <td className="empty" colSpan={4}>
                            No Cloudflare WAF rulesets matched.
                          </td>
                        </tr>
                      ) : null}
                    </tbody>
                  </table>
                </div>
              </Panel>
            </div>
          ) : null}

          {showSection("zones") && data ? (
            <InventoryTablePanel
              emptyText="No Cloudflare zones matched."
              items={data.zones}
              title={`Zones (${data.zones.length})`}
            />
          ) : null}

          {showSection("access_apps") && data ? (
            <InventoryTablePanel
              emptyText="No Cloudflare Access applications matched."
              items={data.accessApps}
              title={`Access applications (${data.accessApps.length})`}
            />
          ) : null}

          {data && (canNext || offset > 0) ? (
            <div className="pager-row">
              <span className="t-mut exposure-subcell">
                Section {activeSectionKey} · offset {offset}
              </span>
              <button
                className="btn-ghost"
                disabled={offset <= 0 || res.loading}
                onClick={() => commitParams(applied, Math.max(0, offset - applied.limit))}
                type="button"
              >
                Previous
              </button>
              <button
                className="btn-ghost"
                disabled={!canNext || nextPageOffset === null || res.loading}
                onClick={() => {
                  if (nextPageOffset !== null) commitParams(applied, nextPageOffset);
                }}
                type="button"
              >
                Next
              </button>
            </div>
          ) : null}
        </div>

        {selected ? (
          <ExposureCloudflareEdgeInspector item={selected} onClose={() => setSelected(null)} />
        ) : null}
      </div>
    </div>
  );
}

function InventoryTablePanel({
  emptyText,
  items,
  title,
}: {
  readonly emptyText: string;
  readonly items: readonly CloudflareResourceRefRow[];
  readonly title: string;
}): React.JSX.Element {
  return (
    <Panel className="flush" title={title}>
      <div className="table-scroll">
        <table className="tbl exposure-table">
          <thead>
            <tr>
              <th>Name</th>
              <th>Resource ID</th>
              <th>Account</th>
              <th>State</th>
            </tr>
          </thead>
          <tbody>
            {items.map((item) => (
              <tr key={item.uid}>
                <td className="t-name mono">{item.name || item.resourceId}</td>
                <td className="mono">{item.resourceId || "—"}</td>
                <td className="mono">{item.accountId || "—"}</td>
                <td>
                  <Badge tone={item.state === "active" ? "teal" : "neutral"}>
                    {item.state || "—"}
                  </Badge>
                </td>
              </tr>
            ))}
            {items.length === 0 ? (
              <tr>
                <td className="empty" colSpan={4}>
                  {emptyText}
                </td>
              </tr>
            ) : null}
          </tbody>
        </table>
      </div>
    </Panel>
  );
}
