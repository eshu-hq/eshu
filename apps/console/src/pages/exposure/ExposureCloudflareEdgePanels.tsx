// pages/exposure/ExposureCloudflareEdgePanels.tsx
// Table panels for Cloudflare DNS records, WAF rulesets, zones, and Access apps (#12795).

import type { SelectedEdgeItem } from "./ExposureCloudflareEdgeInspector";
import { bypassStateTone } from "./exposureTabState";
import type { CloudflareDnsRecordRow, CloudflareResourceRefRow } from "../../api/exposureWorkbench";
import { Badge, Panel } from "../../components/atoms";

export function CloudflareDnsPanel({
  onSelect,
  records,
  selected,
}: {
  readonly onSelect: (next: SelectedEdgeItem | null) => void;
  readonly records: readonly CloudflareDnsRecordRow[];
  readonly selected: SelectedEdgeItem | null;
}): React.JSX.Element {
  return (
    <div data-testid="exposure-edge-dns-panel">
      <Panel
        className="flush"
        sub="GET /api/v0/security/edge/cloudflare · click a record to inspect origin bypass evidence"
        title={`DNS records (${records.length})`}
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
              {records.map((rec) => {
                const isSelected = selected?.kind === "dns" && selected.record.uid === rec.uid;
                return (
                  <tr className={isSelected ? "selected" : undefined} key={rec.uid}>
                    <td className="t-name">
                      <button
                        aria-pressed={isSelected}
                        className="exposure-row-btn"
                        onClick={() => onSelect(isSelected ? null : { kind: "dns", record: rec })}
                        type="button"
                      >
                        <span className="mono">{rec.name || rec.resourceId}</span>
                        <span className="t-mut exposure-subcell">{rec.accountId}</span>
                      </button>
                    </td>
                    <td>
                      <Badge tone={bypassStateTone(rec.originBypassState, rec.originBypassRisk)}>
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
              {records.length === 0 ? (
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
  );
}

export function CloudflareWafPanel({
  onMore,
  onSelect,
  rulesets,
  selected,
  title,
}: {
  readonly onMore?: () => void;
  readonly onSelect: (next: SelectedEdgeItem | null) => void;
  readonly rulesets: readonly CloudflareResourceRefRow[];
  readonly selected: SelectedEdgeItem | null;
  readonly title: string;
}): React.JSX.Element {
  return (
    <div data-testid="exposure-edge-waf-panel">
      <Panel
        action={
          onMore ? (
            <button className="btn-ghost" onClick={onMore} type="button">
              More WAF rulesets →
            </button>
          ) : undefined
        }
        className="flush"
        sub="Click a WAF ruleset to inspect phase, action counts, and expression fingerprints"
        title={title}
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
              {rulesets.map((rs) => {
                const isSelected = selected?.kind === "waf" && selected.ruleset.uid === rs.uid;
                return (
                  <tr className={isSelected ? "selected" : undefined} key={rs.uid}>
                    <td className="t-name">
                      <button
                        aria-pressed={isSelected}
                        className="exposure-row-btn"
                        onClick={() => onSelect(isSelected ? null : { kind: "waf", ruleset: rs })}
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
              {rulesets.length === 0 ? (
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
  );
}

export function CloudflareInventoryPanel({
  emptyText,
  items,
  moreLabel = "View more →",
  onMore,
  title,
}: {
  readonly emptyText: string;
  readonly items: readonly CloudflareResourceRefRow[];
  readonly moreLabel?: string;
  readonly onMore?: () => void;
  readonly title: string;
}): React.JSX.Element {
  return (
    <Panel
      action={
        onMore ? (
          <button className="btn-ghost" onClick={onMore} type="button">
            {moreLabel}
          </button>
        ) : undefined
      }
      className="flush"
      title={title}
    >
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
