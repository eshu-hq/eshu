// pages/repositories/RepositoryLanguagesTab.tsx
// Language Inventory tab of the /repositories workbench (#12804). Two
// server-paged, offset-based reads, each one bounded page per request:
//   - GET /api/v0/repositories/language-inventory   (language buckets)
//   - GET /api/v0/repositories/by-language          (drilldown for one bucket)
// Previous replays the visited-offset history; Retry re-reads the same offset;
// a failed page clears its rows (resetDataOnReload). Mounted only while the
// tab is active, so the other tabs never pay for these reads.
import { useState } from "react";

import { LoadingState, PagerRow, RetryErrorBar } from "./RepositoryPagerParts";
import { RouterSafeLink } from "./RouterSafeLink";
import { usePageHistory } from "./usePageHistory";
import type { EshuApiClient } from "../../api/client";
import {
  loadLanguageInventoryPage,
  loadRepositoriesByLanguagePage,
} from "../../api/repositoryWorkbench";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export const LANGUAGE_PAGE_SIZE = 25;

export function RepositoryLanguagesTab({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [selectedLanguage, setSelectedLanguage] = useState<string | null>(null);
  const [retry, setRetry] = useState(0);
  const pages = usePageHistory("inventory", 0);
  const offset = pages.token;

  const res = useAsyncResource(
    async (signal) =>
      client
        ? loadLanguageInventoryPage(client, { limit: LANGUAGE_PAGE_SIZE, offset }, { signal })
        : null,
    [client, offset, retry],
    {
      enabled: client !== undefined,
      fallbackError: "Failed to load the repository language inventory.",
      initialLoading: client !== undefined,
      resetDataOnReload: true,
    },
  );
  const page = res.data?.data ?? null;
  const languages = page?.languages ?? [];

  return (
    <div className="repo-tab-body" data-testid="repositories-languages-tab">
      {!client ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}
      <div className={selectedLanguage ? "repo-split" : undefined}>
        <Panel
          className="flush"
          title="Language inventory"
          sub={`GET /api/v0/repositories/language-inventory · ${LANGUAGE_PAGE_SIZE} per page`}
        >
          {res.error !== null ? (
            <RetryErrorBar message={res.error} onRetry={() => setRetry((n) => n + 1)} />
          ) : null}
          {res.loading && languages.length === 0 && res.error === null ? (
            <LoadingState message="Loading language inventory…" />
          ) : (
            <div className="table-scroll">
              <table className="tbl">
                <thead>
                  <tr>
                    <th>Language</th>
                    <th>Repositories</th>
                    <th>Files</th>
                    <th>Last indexed</th>
                  </tr>
                </thead>
                <tbody>
                  {languages.map((row) => (
                    <tr
                      className={row.language === selectedLanguage ? "is-sel" : undefined}
                      key={row.language}
                    >
                      <td className="t-name">
                        <button
                          aria-pressed={row.language === selectedLanguage}
                          className="repo-row-btn"
                          onClick={() =>
                            setSelectedLanguage(
                              row.language === selectedLanguage ? null : row.language,
                            )
                          }
                          type="button"
                        >
                          <span className="mono">{row.language}</span>
                        </button>
                      </td>
                      <td className="mono">{row.repositoryCount}</td>
                      <td className="mono">{row.fileCount}</td>
                      <td className="t-mut mono repo-subcell">{row.lastIndexedAt ?? "—"}</td>
                    </tr>
                  ))}
                  {languages.length === 0 && !res.loading && res.error === null ? (
                    <tr>
                      <td className="empty" colSpan={4}>
                        No indexed language buckets from this source.
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          )}
          <PagerRow
            label="Language inventory pagination"
            summary={`Offset ${offset}`}
            canPrevious={pages.depth > 0}
            canNext={page?.nextOffset !== null && page?.nextOffset !== undefined}
            busy={res.loading}
            onPrevious={pages.previous}
            onNext={() => {
              if (page?.nextOffset != null) pages.next(page.nextOffset);
            }}
          />
        </Panel>

        {selectedLanguage ? (
          <LanguageRepositoriesPanel
            client={client}
            key={selectedLanguage}
            language={selectedLanguage}
            onClose={() => setSelectedLanguage(null)}
          />
        ) : null}
      </div>
    </div>
  );
}

function LanguageRepositoriesPanel({
  client,
  language,
  onClose,
}: {
  readonly client?: EshuApiClient;
  readonly language: string;
  readonly onClose: () => void;
}): React.JSX.Element {
  const [retry, setRetry] = useState(0);
  const pages = usePageHistory(language, 0);
  const offset = pages.token;
  const res = useAsyncResource(
    async (signal) =>
      client
        ? loadRepositoriesByLanguagePage(
            client,
            { language, limit: LANGUAGE_PAGE_SIZE, offset },
            { signal },
          )
        : null,
    [client, language, offset, retry],
    {
      enabled: client !== undefined,
      fallbackError: "Failed to load repositories for this language.",
      initialLoading: client !== undefined,
      resetDataOnReload: true,
    },
  );
  const page = res.data?.data ?? null;
  const rows = page?.repositories ?? [];

  return (
    <div className="repo-tab-body" data-testid="repositories-language-drilldown">
      <div className="grid g-2">
        <StatTile
          label="Repositories"
          value={page ? page.repositoryCount : "—"}
          color="var(--blue)"
          sub={page ? `in ${language} family` : "loading"}
        />
        <StatTile
          label="Files"
          value={page ? page.fileCount : "—"}
          color="var(--teal)"
          sub={
            page && page.normalizedLanguages.length > 0
              ? page.normalizedLanguages.join(", ")
              : language
          }
        />
      </div>
      <Panel
        className="flush"
        title={`${language} repositories`}
        sub="GET /api/v0/repositories/by-language"
        action={
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        }
      >
        {res.error !== null ? (
          <RetryErrorBar message={res.error} onRetry={() => setRetry((n) => n + 1)} />
        ) : null}
        {res.loading && rows.length === 0 && res.error === null ? (
          <LoadingState message="Loading repositories…" />
        ) : (
          <table className="tbl">
            <thead>
              <tr>
                <th>Repository</th>
                <th>Family files</th>
                <th>Languages</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.id}>
                  <td className="t-name">
                    <RouterSafeLink
                      to={`/repositories/${encodeURIComponent(row.id)}/source?language=${encodeURIComponent(language)}`}
                    >
                      {row.name}
                    </RouterSafeLink>
                    {row.repoSlug !== "" ? (
                      <span className="t-mut mono repo-subcell"> {row.repoSlug}</span>
                    ) : null}
                  </td>
                  <td className="mono">{row.fileCount ?? "—"}</td>
                  <td>
                    <span className="repo-chip-row">
                      {row.languages.map((entry) => (
                        <Badge key={entry.language} tone="violet">
                          {entry.language} {entry.fileCount}
                        </Badge>
                      ))}
                    </span>
                  </td>
                </tr>
              ))}
              {rows.length === 0 && !res.loading && res.error === null ? (
                <tr>
                  <td className="empty" colSpan={3}>
                    No repositories contain {language} files.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        )}
        <PagerRow
          label="Language repositories pagination"
          summary={page ? `Offset ${offset} of ${page.repositoryCount}` : `Offset ${offset}`}
          canPrevious={pages.depth > 0}
          canNext={page?.nextOffset != null}
          busy={res.loading}
          onPrevious={pages.previous}
          onNext={() => {
            if (page?.nextOffset != null) pages.next(page.nextOffset);
          }}
        />
      </Panel>
    </div>
  );
}
