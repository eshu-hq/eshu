// mockApiDeadCode.ts — Playwright route adapter for the 3 Go dead-code endpoints (#12806):
//   - POST /api/v0/code/dead-code
//   - POST /api/v0/code/dead-code/cross-repo
//   - POST /api/v0/code/dead-code/investigate

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  asRecord,
  badRequest,
  buildAnalysis,
  buildCrossRepoDeadCodeResponse,
  buildDeadCodeInvestigationResponse,
  DEAD_CODE_MAX_OFFSET,
  matchesFilters,
  normalizeLang,
  parseLimit,
  readInt,
  readLowerSet,
  readStr,
  stripInternal,
  type MockDeadCodeResponse,
} from "./mockApiDeadCodeCrossRepo.ts";
import { MOCK_DEAD_CODE_CANDIDATES } from "./mockApiDeadCodeData.ts";

export {
  buildCrossRepoDeadCodeResponse,
  buildDeadCodeInvestigationResponse,
  type MockDeadCodeResponse,
} from "./mockApiDeadCodeCrossRepo.ts";

const VALID_KINDS: ReadonlySet<string> = new Set([
  "Function",
  "Class",
  "Struct",
  "Interface",
  "Trait",
  "SqlFunction",
]);

export async function handleDeadCodeRoute(
  route: Route,
  path: string,
  method: string,
): Promise<boolean> {
  if (method !== "POST") return false;
  if (
    path !== "/api/v0/code/dead-code" &&
    path !== "/api/v0/code/dead-code/cross-repo" &&
    path !== "/api/v0/code/dead-code/investigate"
  ) {
    return false;
  }
  let body: unknown = {};
  try {
    body = route.request().postDataJSON();
  } catch {
    body = {};
  }
  const res =
    path === "/api/v0/code/dead-code"
      ? buildDeadCodeScanResponse(body)
      : path === "/api/v0/code/dead-code/cross-repo"
        ? buildCrossRepoDeadCodeResponse(body)
        : buildDeadCodeInvestigationResponse(body);

  if (res.status === 400) {
    await route.fulfill({
      status: 400,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(null, res.capability, { code: "INVALID_REQUEST", message: res.error }),
      ),
    });
    return true;
  }
  await route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify(envelope(res.data, res.capability)),
  });
  return true;
}

export function buildDeadCodeScanResponse(body: unknown): MockDeadCodeResponse {
  const capability = "code_quality.dead_code";
  const req = asRecord(body);
  const offset = readInt(req.offset, 0);
  if (offset < 0) return badRequest(capability, "offset must be >= 0");
  if (offset > DEAD_CODE_MAX_OFFSET) {
    return badRequest(capability, `offset must be <= ${DEAD_CODE_MAX_OFFSET}`);
  }
  const limitRes = parseLimit(req.limit);
  if (!limitRes.ok) return badRequest(capability, limitRes.error);
  const limit = limitRes.value;

  const candidateKind = readStr(req.candidate_kind);
  if (candidateKind && !VALID_KINDS.has(candidateKind)) {
    return badRequest(capability, "unsupported candidate_kind");
  }
  const repoId = readStr(req.repo_id);
  const language = normalizeLang(readStr(req.language));
  const excluded = readLowerSet(req.exclude_decorated_with);

  const matched = MOCK_DEAD_CODE_CANDIDATES.filter((row) =>
    matchesFilters(row, { candidateKind, excluded, language, repoId }),
  );
  const page = matched.slice(offset, offset + limit);
  const displayTruncated = offset + page.length < matched.length;
  const nextOffset =
    displayTruncated && offset + page.length <= DEAD_CODE_MAX_OFFSET ? offset + page.length : null;

  return {
    capability,
    data: {
      analysis: buildAnalysis(language, excluded.size > 0),
      candidate_kind: candidateKind,
      candidate_scan_limit: 2500,
      candidate_scan_limit_per_label: 2500,
      candidate_scan_pages: 1,
      candidate_scan_rows: matched.length,
      candidate_scan_truncated: false,
      display_truncated: displayTruncated,
      docstring_clip_bytes: 512,
      docstring_clipped_rows: page.filter((r) => r.docstring_clipped === true).length,
      language,
      limit,
      next_offset: nextOffset,
      offset,
      pagination: {
        has_more: nextOffset !== null,
        limit,
        next_args: nextOffset !== null ? { offset: nextOffset } : null,
        offset,
        returned: page.length,
        total: offset + page.length,
        total_kind: "lower_bound",
      },
      repo_id: repoId,
      results: page.map(stripInternal),
      truncated: displayTruncated,
    },
    status: 200,
  };
}
