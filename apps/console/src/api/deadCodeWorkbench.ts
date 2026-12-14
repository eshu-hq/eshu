// api/deadCodeWorkbench.ts
// Loaders for POST /api/v0/code/dead-code/cross-repo and
// POST /api/v0/code/dead-code/investigate (#12806).

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import {
  normalizeCrossRepoDeadCodePage,
  normalizeDeadCodeInvestigationPage,
} from "./deadCodeWorkbenchNormalize";
import type {
  CrossRepoDeadCodePage,
  CrossRepoDeadCodeQuery,
  DeadCodeInvestigationPage,
  DeadCodeInvestigationQuery,
} from "./deadCodeWorkbenchTypes";
import { EshuEnvelopeError } from "./envelope";

export type {
  CrossRepoBucketCounts,
  CrossRepoBucketKey,
  CrossRepoCandidateRow,
  CrossRepoConsumerCoverage,
  CrossRepoConsumerEvidenceItem,
  CrossRepoDeadCodePage,
  CrossRepoDeadCodeQuery,
  CrossRepoEvidenceDetail,
  CrossRepoIncompleteGap,
  DeadCodeInvestigationPage,
  DeadCodeInvestigationQuery,
  DeadCodeSourceHandle,
  InvestigationBucketCounts,
  InvestigationBucketKey,
  InvestigationCandidateRow,
  InvestigationCoverage,
  InvestigationNextCall,
  InvestigationRootPolicy,
} from "./deadCodeWorkbenchTypes";

export async function loadCrossRepoDeadCode(
  client: EshuApiClient,
  query: CrossRepoDeadCodeQuery,
  options?: EshuApiRequestOptions,
): Promise<CrossRepoDeadCodePage> {
  const body = crossRepoPostBody(query);
  const env = options?.signal
    ? await client.post<unknown>("/api/v0/code/dead-code/cross-repo", body, {
        signal: options.signal,
      })
    : await client.post<unknown>("/api/v0/code/dead-code/cross-repo", body);
  if (env.error) throw new EshuEnvelopeError(env.error);
  return normalizeCrossRepoDeadCodePage(env.data, {
    limit: query.limit,
    offset: query.offset ?? 0,
    repoId: query.repoId.trim(),
    truth: {
      freshness: env.truth?.freshness?.state ?? "unknown",
      level: env.truth?.level ?? "derived",
      profile: env.truth?.profile ?? "unknown",
    },
  });
}

export async function loadDeadCodeInvestigation(
  client: EshuApiClient,
  query: DeadCodeInvestigationQuery,
  options?: EshuApiRequestOptions,
): Promise<DeadCodeInvestigationPage> {
  const body = investigationPostBody(query);
  const env = options?.signal
    ? await client.post<unknown>("/api/v0/code/dead-code/investigate", body, {
        signal: options.signal,
      })
    : await client.post<unknown>("/api/v0/code/dead-code/investigate", body);
  if (env.error) throw new EshuEnvelopeError(env.error);
  return normalizeDeadCodeInvestigationPage(env.data, {
    limit: query.limit,
    offset: query.offset ?? 0,
    repoId: query.repoId?.trim() ?? "",
    truth: {
      freshness: env.truth?.freshness?.state ?? "unknown",
      level: env.truth?.level ?? "derived",
      profile: env.truth?.profile ?? "unknown",
    },
  });
}

function crossRepoPostBody(
  query: CrossRepoDeadCodeQuery,
): Record<string, string | number | readonly string[]> {
  const body: Record<string, string | number | readonly string[]> = {
    limit: query.limit,
    repo_id: query.repoId.trim(),
  };
  if (query.offset !== undefined && query.offset > 0) {
    body.offset = Math.trunc(query.offset);
  }
  const language = query.language?.trim();
  if (language) body.language = language;
  if (query.evidenceDetail) body.evidence_detail = query.evidenceDetail;
  const consumers = cleanList(query.consumerRepoIds);
  if (consumers.length > 0) body.consumer_repo_ids = consumers;
  const excluded = cleanList(query.excludeDecoratedWith);
  if (excluded.length > 0) body.exclude_decorated_with = excluded;
  return body;
}

function investigationPostBody(
  query: DeadCodeInvestigationQuery,
): Record<string, string | number | readonly string[]> {
  const body: Record<string, string | number | readonly string[]> = {
    limit: query.limit,
  };
  if (query.offset !== undefined && query.offset > 0) {
    body.offset = Math.trunc(query.offset);
  }
  const repoId = query.repoId?.trim();
  if (repoId) body.repo_id = repoId;
  const language = query.language?.trim();
  if (language) body.language = language;
  const excluded = cleanList(query.excludeDecoratedWith);
  if (excluded.length > 0) body.exclude_decorated_with = excluded;
  return body;
}

function cleanList(items: readonly string[] | undefined): string[] {
  return (items ?? []).map((item) => item.trim()).filter((item) => item.length > 0);
}
