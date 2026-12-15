import { useMemo } from "react";

import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";
import {
  loadSourceBackedSuggestedQuestionsResult,
  type SuggestedQuestion,
} from "../api/suggestedQuestions";
import { useCoalescedResource } from "../hooks/useCoalescedResource";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";

export function useDashboardSuggestedQuestions(
  client: EshuApiClient | undefined,
  live: boolean,
  repositories: readonly RepoListItem[] | undefined,
  repositoryCatalog: RepositoryCatalogState | undefined,
): {
  readonly error: boolean;
  readonly failures: readonly string[];
  readonly questions: readonly SuggestedQuestion[];
} {
  const key = useMemo(
    () =>
      JSON.stringify({
        catalog: repositoryCatalog?.kind ?? "self-loaded",
        repositories: repositories?.map((repository) => repository.id) ?? [],
      }),
    [repositories, repositoryCatalog?.kind],
  );
  const enabled = Boolean(client && live && repositoryCatalog?.kind !== "loading");
  const res = useCoalescedResource(
    () =>
      loadSourceBackedSuggestedQuestionsResult(
        client!,
        repositoryCatalog
          ? {
              repositories: repositoryCatalog.repositories,
              repositoryCatalogUnavailable: repositoryCatalog.kind === "unavailable",
            }
          : {},
      ),
    client,
    key,
    enabled,
  );

  if (!enabled) {
    return { error: false, failures: [], questions: [] };
  }
  if (res.error) {
    return { error: true, failures: [], questions: [] };
  }
  if (!res.data) {
    return { error: false, failures: [], questions: [] };
  }
  const { failures, questions } = res.data;
  return {
    error: failures.length > 0 && questions.length === 0,
    failures,
    questions,
  };
}
