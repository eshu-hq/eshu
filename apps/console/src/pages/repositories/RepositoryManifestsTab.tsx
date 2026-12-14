// pages/repositories/RepositoryManifestsTab.tsx
// Manifest Dependencies tab of the /repositories workbench (#12804). The
// manifest route is repository-scoped (repository_id anchor), so the tab asks
// for one repository first -- picked from the boot catalog already in memory --
// and issues no read until one is applied. The keyset-paged table itself is
// RepositoryManifestSection, shared with the inspector.
import { useState, type FormEvent } from "react";

import { RepositoryManifestSection } from "./RepositoryManifestSection";
import type { EshuApiClient } from "../../api/client";
import { Panel } from "../../components/atoms";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";

export function RepositoryManifestsTab({
  client,
  repositoryCatalog,
}: {
  readonly client?: EshuApiClient;
  readonly repositoryCatalog?: RepositoryCatalogState;
}): React.JSX.Element {
  const repos = repositoryCatalog?.repositories ?? [];
  const [draft, setDraft] = useState("");
  const [applied, setApplied] = useState("");

  function resolve(value: string): string {
    const needle = value.trim();
    if (needle === "") return "";
    const match = repos.find(
      (repo) => repo.id === needle || repo.name === needle || repo.repoSlug === needle,
    );
    return match?.id ?? needle;
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    setApplied(resolve(draft));
  }

  const appliedRow = repos.find((repo) => repo.id === applied) ?? null;

  return (
    <div className="repo-tab-body" data-testid="repositories-manifests-tab">
      {!client ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}
      <form className="repo-filter-bar" onSubmit={handleSubmit}>
        <label className="repo-filter-field">
          <span>Repository</span>
          <input
            aria-label="Manifest repository"
            list="repo-manifest-options"
            onChange={(event) => setDraft(event.target.value)}
            placeholder="name, org/name, or repository id"
            type="text"
            value={draft}
          />
          <datalist id="repo-manifest-options">
            {repos.slice(0, 200).map((repo) => (
              <option key={repo.id} value={repo.repoSlug || repo.name}>
                {repo.name}
              </option>
            ))}
          </datalist>
        </label>
        <div className="repo-filter-actions">
          <button className="btn-ghost active" type="submit">
            Show dependencies
          </button>
        </div>
      </form>
      <Panel
        className="flush"
        title={appliedRow ? `${appliedRow.name} manifest dependencies` : "Manifest dependencies"}
        sub="GET /api/v0/repository/manifest-dependencies · declared, not resolved"
      >
        {applied === "" ? (
          <p className="empty">Choose a repository to list its declared manifest dependencies.</p>
        ) : (
          <div className="repo-error-pad">
            <RepositoryManifestSection client={client} key={applied} repositoryId={applied} />
          </div>
        )}
      </Panel>
    </div>
  );
}
