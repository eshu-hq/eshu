// pages/repositories/RepositoryFreshnessChip.tsx
// One-shot, on-demand freshness indicator for the Repositories page's
// selected-row detail panel (issue #5143). Lazy-loaded from
// RepositoriesPage.tsx (mirrors OperationsLiveBoard.tsx, issue #5137) so its
// code and the repositoryFreshness adapter ship in their own chunk instead of
// growing the eagerly loaded main bundle.
//
// Fetches exactly once per selected repository -- selecting a row is already
// an explicit, bounded, on-demand action (RepositoriesPage.tsx), so this never
// fires the freshness read for every row on page load. No polling here: the
// fuller, polling freshness surface lives on the repo source detail page
// (see RepositoryFreshnessSection.tsx).
import type { EshuApiClient } from "../../api/client";
import { loadRepositoryFreshness, type RepositoryFreshness } from "../../api/repositoryFreshness";
import { FreshnessChip } from "../../components/FreshnessChip";
import { useAsyncResource } from "../../hooks/useAsyncResource";

interface ScopedFreshness {
  readonly repoId: string;
  readonly freshness: RepositoryFreshness;
}

export function RepositoryFreshnessRow({
  client,
  repoId,
}: {
  readonly client?: EshuApiClient;
  readonly repoId: string;
}): React.JSX.Element | null {
  // useAsyncResource owns cancellation (#12804): a row switch aborts the
  // previous repository's in-flight read instead of merely ignoring it.
  const res = useAsyncResource<ScopedFreshness | null>(
    async (signal) =>
      client
        ? {
            repoId,
            freshness: await loadRepositoryFreshness(client, repoId, { signal }),
          }
        : null,
    [client, repoId],
    {
      enabled: client !== undefined && repoId !== "",
      fallbackError: "Failed to load repository freshness.",
      resetDataOnReload: true,
    },
  );

  // The result is tagged with the repository it belongs to, so the render
  // between a row switch and the next effect never shows the previous row's
  // verdict for the new selection.
  const freshness = res.data?.repoId === repoId ? res.data.freshness : null;

  // Graceful degrade: an unavailable read hides the chip entirely rather than
  // showing a broken or fabricated badge (issue #5143 acceptance criteria).
  if (freshness === null || freshness.provenance === "unavailable") return null;
  return <FreshnessChip freshness={freshness} />;
}

// Default export lets RepositoriesPage.tsx's React.lazy() import the module
// directly (`lazy(() => import(...))`) instead of a `.then((m) => ({default:
// m.X}))` mapper, trimming a few bytes from the eagerly loaded caller under
// the console's tight main-bundle budget (scripts/console-bundle-budget.mjs).
export default RepositoryFreshnessRow;
