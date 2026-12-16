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
  CloudflareDnsPanel,
  CloudflareInventoryPanel,
  CloudflareWafPanel,
} from "./ExposureCloudflareEdgePanels";
import {
  CLOUDFLARE_SECTION_OPTIONS,
  parseCloudflareSection,
  parseNonNegativeOffset,
  parseOptionalBoolFilter,
  parsePositiveLimit,
} from "./exposureTabState";
import type { EshuApiClient } from "../../api/client";
import { loadCloudflareEdgePage, type CloudflareEdgeSection } from "../../api/exposureWorkbench";
import { StatTile, TruthChip } from "../../components/atoms";
import { fmt, uiTruth } from "../../console/types";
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
      resetDataOnReload: true,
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
  // Never fall back to top-level next_offset/truncated when section=all if
  // section_pagination.dns_records is present: Go copies inventory next_args
  // onto top-level pagination when DNS is complete but zones/WAF/Access are truncated.
  const canNext = activePageInfo
    ? activePageInfo.truncated && activePageInfo.nextOffset !== null
    : Boolean(data?.truncated && data.nextOffset !== null);
  const nextPageOffset = activePageInfo ? activePageInfo.nextOffset : (data?.nextOffset ?? null);
  const showSection = (sec: Exclude<CloudflareEdgeSection, "all">): boolean =>
    applied.section === "all" || applied.section === sec;
  const secCount = (sec: "zones" | "waf_rulesets" | "access_apps", n: number): string =>
    data?.sectionPagination[sec]?.truncated ? `${n}+` : String(n);
  const wafFetched = showSection("waf_rulesets");
  const zonesFetched = showSection("zones");
  const accessFetched = showSection("access_apps");
  const wafTileValue = !summary
    ? "—"
    : wafFetched
      ? secCount("waf_rulesets", summary.wafRulesetsCount)
      : "—";
  const wafTileSub = !summary
    ? "edge controls"
    : !wafFetched && !zonesFetched && !accessFetched
      ? `not fetched in ${applied.section} view`
      : [
          zonesFetched ? `${secCount("zones", summary.zonesCount)} zones` : null,
          accessFetched ? `${secCount("access_apps", summary.accessAppsCount)} Access apps` : null,
        ]
          .filter(Boolean)
          .concat(["on page"])
          .join(" · ");
  const hasActiveFilters = Boolean(
    applied.section !== "all" ||
    applied.accountId ||
    applied.originBypassState ||
    applied.proxied ||
    applied.originBypassRisk ||
    applied.query ||
    applied.limit !== 25,
  );

  function focusSectionAtOffset(
    sec: Exclude<CloudflareEdgeSection, "all">,
    nextOffset: number,
  ): void {
    const updated = { ...applied, section: sec };
    setDraft(updated);
    commitParams(updated, nextOffset);
  }

  function sectionMoreHandler(
    sec: "zones" | "waf_rulesets" | "access_apps",
  ): (() => void) | undefined {
    const sp = data?.sectionPagination[sec];
    if (applied.section !== "all" || !sp?.truncated || sp.nextOffset === null) {
      return undefined;
    }
    const nextOff = sp.nextOffset;
    return () => focusSectionAtOffset(sec, nextOff);
  }

  return (
    <div className="exposure-tab-body" data-testid="exposure-edge-tab">
      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      <div className="grid g-4">
        <StatTile
          color="var(--ember)"
          label="DNS records"
          sub={summary ? `${fmt(summary.proxiedRecords)} proxied` : "edge DNS"}
          value={summary ? fmt(summary.totalDnsRecords) : "—"}
        />
        <StatTile
          color="var(--crit)"
          label="Origin bypass risks"
          sub={summary ? `${fmt(summary.downstreamToxicHosts)} toxic hosts` : "exposed origins"}
          value={summary ? fmt(summary.originBypassRisks) : "—"}
        />
        <StatTile
          color="var(--teal)"
          label="Protected origins"
          sub="Cloudflare-only ingress"
          value={summary ? fmt(summary.protectedRecords) : "—"}
        />
        <StatTile
          color="var(--blue)"
          label="WAF rulesets (page)"
          sub={wafTileSub}
          value={wafTileValue}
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
            <CloudflareDnsPanel
              onSelect={setSelected}
              records={data.dnsRecords}
              selected={selected}
            />
          ) : null}

          {showSection("waf_rulesets") && data ? (
            <CloudflareWafPanel
              onMore={sectionMoreHandler("waf_rulesets")}
              onSelect={setSelected}
              rulesets={data.wafRulesets}
              selected={selected}
              title={`WAF rulesets (${secCount("waf_rulesets", data.wafRulesets.length)})`}
            />
          ) : null}

          {showSection("zones") && data ? (
            <CloudflareInventoryPanel
              emptyText="No Cloudflare zones matched."
              items={data.zones}
              moreLabel="More zones →"
              onMore={sectionMoreHandler("zones")}
              title={`Zones (${secCount("zones", data.zones.length)})`}
            />
          ) : null}

          {showSection("access_apps") && data ? (
            <CloudflareInventoryPanel
              emptyText="No Cloudflare Access applications matched."
              items={data.accessApps}
              moreLabel="More Access apps →"
              onMore={sectionMoreHandler("access_apps")}
              title={`Access applications (${secCount("access_apps", data.accessApps.length)})`}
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
