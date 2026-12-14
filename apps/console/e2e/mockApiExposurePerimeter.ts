// mockApiExposurePerimeter.ts — Wire-faithful Playwright E2E builders for:
//   - GET /api/v0/security/network/security-groups
//   - GET /api/v0/security/edge/cloudflare
// Mirrors Go validation, sorting, include_rules, and section_pagination (#12795).

import type { MockExposureResponse } from "./mockApiExposureCompute.ts";
import {
  MOCK_CLOUDFLARE_ACCESS_APPS,
  MOCK_CLOUDFLARE_DNS_RECORDS,
  MOCK_CLOUDFLARE_WAF_RULESETS,
  MOCK_CLOUDFLARE_ZONES,
  MOCK_SECURITY_GROUPS,
  type MockCloudflareDnsWire,
  type MockCloudflareResourceWire,
  type MockSecurityGroupWire,
} from "./mockApiExposurePerimeterData.ts";

const MAX_OFFSET = 100000;
const VALID_RISKS = new Set(["public_non_web", "public_all_egress", "ssh", "db_ports", "unused"]);
const VALID_SECTIONS = new Set(["all", "dns_records", "zones", "waf_rulesets", "access_apps"]);
const VALID_BYPASS_STATES = new Set(["bypass_risk", "protected", "unknown"]);

function parseIntParam(
  params: URLSearchParams,
  name: string,
  fallback: number,
  min: number,
  max: number,
): { readonly ok: true; readonly value: number } | { readonly ok: false; readonly detail: string } {
  if (!params.has(name)) return { ok: true, value: fallback };
  const raw = (params.get(name) ?? "").trim();
  if (!/^-?\d+$/.test(raw)) {
    return { ok: false, detail: `${name} must be an integer between ${min} and ${max}` };
  }
  const v = Number.parseInt(raw, 10);
  if (v < min || v > max) {
    return { ok: false, detail: `${name} must be an integer between ${min} and ${max}` };
  }
  return { ok: true, value: v };
}

function parseBoolStrict(
  params: URLSearchParams,
  name: string,
):
  | { readonly ok: true; readonly value: boolean | null }
  | { readonly ok: false; readonly detail: string } {
  if (!params.has(name)) return { ok: true, value: null };
  const raw = (params.get(name) ?? "").trim().toLowerCase();
  if (raw === "true") return { ok: true, value: true };
  if (raw === "false") return { ok: true, value: false };
  return { ok: false, detail: `${name} must be true or false` };
}

export function buildSecurityGroupsResponse(
  params: URLSearchParams,
  rows: readonly MockSecurityGroupWire[] = MOCK_SECURITY_GROUPS,
): MockExposureResponse {
  const capability = "security.network.security_groups";
  const accountId = (params.get("account_id") ?? "").trim();
  const region = (params.get("region") ?? "").trim();
  const query = (params.get("q") ?? "").trim();
  const risk = (params.get("risk") ?? "").trim().toLowerCase();
  if (accountId.length > 128)
    return { capability, error: "account_id must be 1..128 characters", status: 400 };
  if (region.length > 64)
    return { capability, error: "region must be 1..64 characters", status: 400 };
  if (query.length > 128) return { capability, error: "q must be 1..128 characters", status: 400 };
  if (risk !== "" && !VALID_RISKS.has(risk)) {
    return {
      capability,
      error: "risk must be one of public_non_web, public_all_egress, ssh, db_ports, unused",
      status: 400,
    };
  }
  const includeRules = parseBoolStrict(params, "include_rules");
  if (!includeRules.ok) return { capability, error: includeRules.detail, status: 400 };
  const limit = parseIntParam(params, "limit", 25, 1, 100);
  if (!limit.ok) return { capability, error: limit.detail, status: 400 };
  const offset = parseIntParam(params, "offset", 0, 0, MAX_OFFSET);
  if (!offset.ok) return { capability, error: offset.detail, status: 400 };

  const qLower = query.toLowerCase();
  const matched = rows
    .filter((sg) => {
      if (accountId && sg.account_id !== accountId) return false;
      if (region && sg.region !== region) return false;
      if (risk && !sg.risk_flags.includes(risk)) return false;
      if (
        qLower &&
        !sg.name.toLowerCase().includes(qLower) &&
        !sg.resource_id.toLowerCase().includes(qLower) &&
        !sg.uid.toLowerCase().includes(qLower)
      ) {
        return false;
      }
      return true;
    })
    .sort((a, b) => {
      if (a.risk_flags.length !== b.risk_flags.length)
        return b.risk_flags.length - a.risk_flags.length;
      if (a.internet_ingress_count !== b.internet_ingress_count) {
        return b.internet_ingress_count - a.internet_ingress_count;
      }
      if (a.attached_eni_count !== b.attached_eni_count) {
        return b.attached_eni_count - a.attached_eni_count;
      }
      return a.uid.localeCompare(b.uid);
    });

  const window = matched.slice(offset.value, offset.value + limit.value);
  const truncated = offset.value + window.length < matched.length;
  const nextOffset =
    truncated && offset.value + window.length <= MAX_OFFSET ? offset.value + window.length : null;
  const withRules = includeRules.value !== false;
  const items = window.map((sg) =>
    withRules ? sg : { ...sg, egress_rules: [], ingress_rules: [] },
  );

  return {
    capability,
    data: {
      count: items.length,
      filters: {
        ...(accountId ? { account_id: accountId } : {}),
        ...(query ? { q: query } : {}),
        ...(region ? { region } : {}),
        ...(risk ? { risk } : {}),
      },
      limit: limit.value,
      ...(nextOffset !== null ? { next_offset: nextOffset } : {}),
      offset: offset.value,
      pagination: {
        has_more: truncated,
        limit: limit.value,
        offset: offset.value,
        returned: items.length,
        total_count: matched.length,
        total_count_accuracy: "exact",
      },
      scoped: false,
      security_groups: items,
      total_matched: matched.length,
      truncated,
    },
    status: 200,
  };
}

function buildSectionPage(
  sec: string,
  returned: number,
  limit: number,
  offset: number,
  total: number,
  truncated: boolean,
): Record<string, unknown> {
  const nextOff = truncated && offset + returned <= MAX_OFFSET ? offset + returned : null;
  return {
    count: returned,
    limit,
    ...(nextOff !== null ? { next_offset: nextOff } : {}),
    offset,
    pagination: {
      has_more: truncated,
      limit,
      ...(nextOff !== null && sec !== "dns_records"
        ? { next_args: { limit, offset: nextOff, section: sec } }
        : {}),
      offset,
      returned,
      total_count: total,
      total_count_accuracy: "exact",
    },
    truncated,
  };
}

export function buildCloudflareEdgeResponse(
  params: URLSearchParams,
  corpus: {
    readonly accessApps?: readonly MockCloudflareResourceWire[];
    readonly dnsRecords?: readonly MockCloudflareDnsWire[];
    readonly wafRulesets?: readonly MockCloudflareResourceWire[];
    readonly zones?: readonly MockCloudflareResourceWire[];
  } = {},
): MockExposureResponse {
  const capability = "security.edge.cloudflare";
  const accountId = (params.get("account_id") ?? "").trim();
  const query = (params.get("q") ?? "").trim();
  const bypassState = (params.get("origin_bypass_state") ?? "").trim().toLowerCase();
  const section = (params.get("section") ?? "all").trim().toLowerCase() || "all";

  if (accountId.length > 128)
    return { capability, error: "account_id must be 1..128 characters", status: 400 };
  if (query.length > 128) return { capability, error: "q must be 1..128 characters", status: 400 };
  if (bypassState !== "" && !VALID_BYPASS_STATES.has(bypassState)) {
    return {
      capability,
      error: "origin_bypass_state must be one of bypass_risk, protected, unknown",
      status: 400,
    };
  }
  if (!VALID_SECTIONS.has(section)) {
    return {
      capability,
      error: "section must be one of all, dns_records, zones, waf_rulesets, access_apps",
      status: 400,
    };
  }
  const proxied = parseBoolStrict(params, "proxied");
  if (!proxied.ok) return { capability, error: proxied.detail, status: 400 };
  const bypassRisk = parseBoolStrict(params, "origin_bypass_risk");
  if (!bypassRisk.ok) return { capability, error: bypassRisk.detail, status: 400 };

  const limit = parseIntParam(params, "limit", 25, 1, 100);
  if (!limit.ok) return { capability, error: limit.detail, status: 400 };
  const offset = parseIntParam(params, "offset", 0, 0, MAX_OFFSET);
  if (!offset.ok) return { capability, error: offset.detail, status: 400 };
  const zonesOffset = parseIntParam(params, "zones_offset", 0, 0, MAX_OFFSET);
  if (!zonesOffset.ok) return { capability, error: zonesOffset.detail, status: 400 };
  const wafOffset = parseIntParam(params, "waf_rulesets_offset", 0, 0, MAX_OFFSET);
  if (!wafOffset.ok) return { capability, error: wafOffset.detail, status: 400 };
  const accessOffset = parseIntParam(params, "access_apps_offset", 0, 0, MAX_OFFSET);
  if (!accessOffset.ok) return { capability, error: accessOffset.detail, status: 400 };

  const allDns = corpus.dnsRecords ?? MOCK_CLOUDFLARE_DNS_RECORDS;
  const allZones = corpus.zones ?? MOCK_CLOUDFLARE_ZONES;
  const allWaf = corpus.wafRulesets ?? MOCK_CLOUDFLARE_WAF_RULESETS;
  const allAccess = corpus.accessApps ?? MOCK_CLOUDFLARE_ACCESS_APPS;

  const qLower = query.toLowerCase();
  const matchedDns = allDns
    .filter((rec) => {
      if (accountId && rec.account_id !== accountId) return false;
      if (proxied.value !== null && rec.proxied !== proxied.value) return false;
      if (bypassRisk.value !== null && rec.origin_bypass_risk !== bypassRisk.value) return false;
      if (bypassState && rec.origin_bypass_state !== bypassState) return false;
      if (
        qLower &&
        !rec.name.toLowerCase().includes(qLower) &&
        !rec.resource_id.toLowerCase().includes(qLower) &&
        !rec.uid.toLowerCase().includes(qLower)
      ) {
        return false;
      }
      return true;
    })
    .sort((a, b) => {
      if (a.origin_bypass_risk !== b.origin_bypass_risk) return a.origin_bypass_risk ? -1 : 1;
      if (a.proxied !== b.proxied) return a.proxied ? -1 : 1;
      return a.name.localeCompare(b.name) || a.uid.localeCompare(b.uid);
    });

  const filterInv = (items: readonly MockCloudflareResourceWire[]) =>
    items
      .filter((item) => !accountId || item.account_id === accountId)
      .sort((a, b) => a.name.localeCompare(b.name) || a.uid.localeCompare(b.uid));

  const include = (sec: string) => section === "all" || section === sec;
  const sectionPages: Record<string, Record<string, unknown>> = {};
  let truncated = false;

  const dnsPage = include("dns_records")
    ? matchedDns.slice(offset.value, offset.value + limit.value)
    : [];
  const dnsTrunc = include("dns_records") && offset.value + dnsPage.length < matchedDns.length;
  if (include("dns_records")) {
    sectionPages.dns_records = buildSectionPage(
      "dns_records",
      dnsPage.length,
      limit.value,
      offset.value,
      matchedDns.length,
      dnsTrunc,
    );
    if (dnsTrunc) truncated = true;
  }

  const invSlice = (
    sec: "zones" | "waf_rulesets" | "access_apps",
    src: readonly MockCloudflareResourceWire[],
    secOffset: number,
  ): MockCloudflareResourceWire[] => {
    if (!include(sec)) return [];
    const filtered = filterInv(src);
    const effectiveOffset = section === sec ? offset.value : secOffset;
    const page = filtered.slice(effectiveOffset, effectiveOffset + limit.value);
    const secTrunc = effectiveOffset + page.length < filtered.length;
    sectionPages[sec] = buildSectionPage(
      sec,
      page.length,
      limit.value,
      effectiveOffset,
      filtered.length,
      secTrunc,
    );
    if (secTrunc) truncated = true;
    return page;
  };

  const zones = invSlice("zones", allZones, zonesOffset.value);
  const wafRulesets = invSlice("waf_rulesets", allWaf, wafOffset.value);
  const accessApps = invSlice("access_apps", allAccess, accessOffset.value);

  const topKey = section === "all" ? "dns_records" : section;
  const baseTop =
    sectionPages[topKey] ?? buildSectionPage(topKey, 0, limit.value, offset.value, 0, false);
  const topPagination: Record<string, unknown> = {
    ...(baseTop.pagination as Record<string, unknown>),
  };
  // Mirror Go edge_cloudflare.go:225-232: when section=all and DNS is not
  // truncated but an inventory section is, adopt that section's next_args on
  // top-level pagination while keeping top-level next_offset omitted.
  if (section === "all" && baseTop.truncated !== true && truncated) {
    for (const sec of ["zones", "waf_rulesets", "access_apps"] as const) {
      const sp = sectionPages[sec];
      if (sp?.truncated === true) {
        topPagination.has_more = true;
        topPagination.total_count_accuracy = "lower_bound";
        topPagination.next_args = (sp.pagination as Record<string, unknown>).next_args;
        break;
      }
    }
  }
  // Synthetic mock DNS rows reference disjoint origins, so summing
  // downstream_toxic_host_count across the page matches distinct toxic hosts.
  const downstreamToxicHosts = dnsPage.reduce((sum, r) => sum + r.downstream_toxic_host_count, 0);

  return {
    capability,
    data: {
      access_apps: accessApps,
      count: Number(baseTop.count ?? 0),
      dns_records: dnsPage,
      filters: {
        ...(accountId ? { account_id: accountId } : {}),
        ...(bypassRisk.value !== null ? { origin_bypass_risk: bypassRisk.value } : {}),
        ...(bypassState ? { origin_bypass_state: bypassState } : {}),
        ...(proxied.value !== null ? { proxied: proxied.value } : {}),
        ...(query ? { q: query } : {}),
        ...(section !== "all" ? { section } : {}),
      },
      limit: limit.value,
      ...(typeof baseTop.next_offset === "number" ? { next_offset: baseTop.next_offset } : {}),
      offset: Number(baseTop.offset ?? offset.value),
      pagination: topPagination,
      scoped: false,
      section_pagination: sectionPages,
      summary: {
        access_apps_count: accessApps.length,
        downstream_toxic_hosts: downstreamToxicHosts,
        origin_bypass_risks: matchedDns.filter((r) => r.origin_bypass_risk).length,
        protected_records: matchedDns.filter((r) => r.origin_bypass_state === "protected").length,
        proxied_records: matchedDns.filter((r) => r.proxied).length,
        total_dns_records: matchedDns.length,
        waf_rulesets_count: wafRulesets.length,
        zones_count: zones.length,
      },
      truncated,
      waf_rulesets: wafRulesets,
      zones,
    },
    status: 200,
  };
}
