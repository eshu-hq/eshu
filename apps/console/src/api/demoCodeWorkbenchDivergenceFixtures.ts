// api/demoCodeWorkbenchDivergenceFixtures.ts
// Divergence demo doubles for /code-graph (#12805).

import type { DemoCodeResult } from "./demoCodeWorkbenchFixtures";

function s(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}
function n(v: unknown, fallback: number): number {
  return typeof v === "number" && Number.isFinite(v) ? Math.trunc(v) : fallback;
}
function invalid(capability: string, message: string): DemoCodeResult {
  return { capability, data: null, error: { code: "invalid_argument", message } };
}
function pageMeta(count: number, limit: number, offset: number, truncated: boolean) {
  return {
    count_basis: "lower_bound",
    has_more: truncated,
    limit,
    next_args: truncated ? { offset: offset + count } : null,
    offset,
    returned: count,
    truncated,
  };
}
function slicePage<T>(rows: readonly T[], limit: number, offset: number) {
  const page = rows.slice(offset, offset + limit);
  const truncated = offset + page.length < rows.length;
  return {
    next_offset: truncated && page.length > 0 ? offset + page.length : null,
    page,
    truncated,
  };
}

const KIND_SHORT = ["exact", "renamed", "drifted", "wrapper_bypass", "convention_outlier"] as const;
const KIND_SET = new Set([
  "",
  ...KIND_SHORT,
  ...KIND_SHORT.map((k) => `parallel_implementation.${k}`),
]);

function findingRow(index: number, repoId: string) {
  const short = KIND_SHORT[index % KIND_SHORT.length] ?? "exact";
  const fingerprint = `fp-demo-${index + 1}`;
  return {
    finding_id: `finding:demo:${fingerprint}`,
    fingerprint,
    kind: `parallel_implementation.${short}`,
    members: [0, 1].map((m) => ({
      end_line: 30 + m * 10,
      entity_id: `content-entity:demo:dup-${index + 1}-${m + 1}`,
      entity_name: `duplicateHelper${index + 1}`,
      entity_type: "Function",
      file_path: `src/dup/helper${index + 1}_${m + 1}.ts`,
      language: "typescript",
      package: "src/dup",
      relative_path: `src/dup/helper${index + 1}_${m + 1}.ts`,
      repo_id: repoId,
      source_handle: {
        content_tool: "get_file_lines",
        drilldown_tool: "get_entity_context",
        end_line: 30 + m * 10,
        entity_id: `content-entity:demo:dup-${index + 1}-${m + 1}`,
        file_path: `src/dup/helper${index + 1}_${m + 1}.ts`,
        relative_path: `src/dup/helper${index + 1}_${m + 1}.ts`,
        repo_id: repoId,
        start_line: 5 + m * 10,
      },
      start_line: 5 + m * 10,
      token_count: 40,
    })),
    members_truncated: false,
    reasons: [{ code: "members_x_tokens", sentence: "2 members share 40 tokens.", value: 80 }],
    score: 80 - index,
    total_members: 2,
  };
}

function allFindings(repoId: string) {
  return Array.from({ length: 30 }, (_, i) => findingRow(i, repoId));
}

export function demoDivergenceFindings(
  capability: string,
  b: Record<string, unknown>,
): DemoCodeResult {
  if (s(b["repo_id"]) === "") return invalid(capability, "repo_id is required");
  const kind = s(b["kind"]);
  if (!KIND_SET.has(kind)) {
    return invalid(
      capability,
      'kind must be one of: "", "exact", "renamed", "drifted", "wrapper_bypass", "convention_outlier" (qualified "parallel_implementation.*" spellings accepted)',
    );
  }
  const limitRaw = n(b["limit"], 0);
  const offset = n(b["offset"], 0);
  if (limitRaw < 0) return invalid(capability, "limit must be >= 1");
  if (limitRaw > 100) return invalid(capability, "limit must be <= 100");
  if (offset < 0) return invalid(capability, "offset must be >= 0");
  if (offset > 10000) return invalid(capability, "offset must be <= 10000");
  const limit = limitRaw <= 0 ? 25 : limitRaw;
  const short = kind.replace("parallel_implementation.", "");
  const rows = allFindings(s(b["repo_id"])).filter(
    (row) => short === "" || row.kind === `parallel_implementation.${short}`,
  );
  const { page, truncated, next_offset } = slicePage(rows, limit, offset);
  return {
    capability,
    data: {
      count: page.length,
      findings: page,
      kind,
      limit,
      next_offset,
      offset,
      pagination: pageMeta(page.length, limit, offset, truncated),
      repo_id: s(b["repo_id"]),
      source_backend: "postgres_content_store",
      suppressions: { test_file: 1 },
      truncated,
    },
  };
}

export function demoDivergenceReport(
  capability: string,
  b: Record<string, unknown>,
): DemoCodeResult {
  if (s(b["repo_id"]) === "") return invalid(capability, "repo_id is required");
  const topRaw = n(b["top_per_kind"], 0);
  const limitRaw = n(b["limit"], 0);
  const offset = n(b["offset"], 0);
  if (topRaw < 0) return invalid(capability, "top_per_kind must be >= 0");
  if (topRaw > 10) return invalid(capability, "top_per_kind must be <= 10");
  if (limitRaw < 0) return invalid(capability, "limit must be >= 1");
  if (limitRaw > 10) return invalid(capability, "limit must be <= 10");
  if (limitRaw > 0 && topRaw > 0 && limitRaw !== topRaw) {
    return invalid(capability, "limit and top_per_kind must match when both are provided");
  }
  if (offset < 0) return invalid(capability, "offset must be >= 0");
  if (offset > 10000) return invalid(capability, "offset must be <= 10000");
  const topN = topRaw > 0 ? topRaw : limitRaw > 0 ? limitRaw : 3;
  const rows = allFindings(s(b["repo_id"]));
  const counts: Record<string, number> = {};
  const top: Record<string, unknown[]> = {};
  const truncated: Record<string, boolean> = {};
  for (const short of KIND_SHORT) {
    const qualified = `parallel_implementation.${short}`;
    const kindRows = rows.filter((row) => row.kind === qualified);
    counts[qualified] = kindRows.length;
    top[qualified] = kindRows.slice(offset, offset + topN);
    truncated[qualified] = offset + topN < kindRows.length;
  }
  const anyMore = Object.values(truncated).some(Boolean);
  return {
    capability,
    data: {
      counts,
      limit: topN,
      next_offset: anyMore ? offset + topN : null,
      offset,
      pagination: pageMeta(topN, topN, offset, anyMore),
      repo_id: s(b["repo_id"]),
      source_backend: "postgres_content_store",
      suppressions: { test_file: 1 },
      top,
      top_per_kind: topN,
      total: rows.length,
      truncated,
    },
  };
}

export function demoDivergenceInvestigate(
  capability: string,
  b: Record<string, unknown>,
): DemoCodeResult {
  if (s(b["repo_id"]) === "") return invalid(capability, "repo_id is required");
  const kind = s(b["kind"]);
  if (kind === "" || !KIND_SET.has(kind)) {
    return invalid(
      capability,
      'kind must be one of: "exact", "renamed", "drifted", "wrapper_bypass", "convention_outlier" (qualified "parallel_implementation.*" spellings accepted)',
    );
  }
  if (s(b["fingerprint"]) === "") return invalid(capability, "fingerprint is required");
  const short = kind.replace("parallel_implementation.", "");
  const found = allFindings(s(b["repo_id"])).find(
    (row) =>
      row.fingerprint === s(b["fingerprint"]) && row.kind === `parallel_implementation.${short}`,
  );
  if (!found) {
    return {
      capability,
      data: null,
      error: { code: "not_found", message: "divergence finding not found" },
    };
  }
  return {
    capability,
    data: {
      finding: found,
      next_steps: [
        {
          args: { end: "chargeCard", start: "handleCheckout" },
          purpose: "Trace member reachability.",
          tool: "call-chain",
        },
      ],
      repo_id: s(b["repo_id"]),
      suppressions: {},
      truncated: false,
    },
  };
}
