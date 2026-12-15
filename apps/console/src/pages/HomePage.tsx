import { useNavigate } from "react-router";

import { EshuApiClient } from "../api/client";
import { loadSearchCandidates } from "../api/liveData";
import type { SearchCandidate } from "../api/mockData";
import { SearchCommand } from "../components/SearchCommand";
import { loadConsoleEnvironment } from "../config/environment";
import { useAsyncResource } from "../hooks/useAsyncResource";

export function HomePage(): React.JSX.Element {
  const navigate = useNavigate();
  const candidatesRes = useAsyncResource<readonly SearchCandidate[]>(
    () => {
      const environment = loadConsoleEnvironment();
      const client =
        environment.mode === "private"
          ? new EshuApiClient({
              apiKey: environment.apiKey,
              baseUrl: environment.apiBaseUrl,
            })
          : undefined;
      return loadSearchCandidates({ client, mode: environment.mode });
    },
    [],
    {
      enabled: true,
      initialLoading: true,
      fallbackError: "Local Eshu API unavailable.",
    },
  );
  const candidates = candidatesRes.data ?? [];
  const unavailable = Boolean(candidatesRes.error);

  return (
    <section className="home-page">
      <div className="page-intro">
        <h1>Story</h1>
        <p>
          Search for a repository, service, or workload to open a read-only workspace with story,
          evidence, deployment, code, findings, and freshness.
        </p>
      </div>
      {unavailable ? <p className="inline-state">Local Eshu API unavailable.</p> : null}
      <SearchCommand
        candidates={candidates}
        onSelect={(candidate) => {
          void navigate(`/workspace/${candidate.kind}/${encodeURIComponent(candidate.id)}`);
        }}
      />
    </section>
  );
}
