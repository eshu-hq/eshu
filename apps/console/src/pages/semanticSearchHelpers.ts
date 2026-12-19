// pages/semanticSearchHelpers.ts
// URL query parsing and authorized repository catalog resolution for SemanticSearchPage.
import type { RepoListItem } from "../api/repoCatalog";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";

export interface SemanticSearchRequest {
  readonly repoId: string;
  readonly query: string;
  readonly languages: readonly string[];
}

export function requestFromSearch(params: URLSearchParams): SemanticSearchRequest {
  const languagesParam = params.get("languages") ?? "";
  return {
    repoId: params.get("repo") ?? "",
    query: params.get("q") ?? "",
    languages: languagesParam
      .split(",")
      .map((value) => value.trim())
      .filter((value) => value.length > 0),
  };
}

export type RepositoryResolution =
  | { readonly status: "empty"; readonly message: string }
  | { readonly status: "resolved"; readonly message: ""; readonly repository: RepoListItem }
  | { readonly status: "unresolved"; readonly message: string };

export function resolveRepository(
  catalog: RepositoryCatalogState,
  requestedValue: string,
): RepositoryResolution {
  const requested = requestedValue.trim();
  if (catalog.kind === "loading") {
    return { status: "unresolved", message: "Repository catalog is still loading." };
  }
  if (catalog.kind === "unavailable") {
    return {
      status: "unresolved",
      message: `Repository catalog unavailable: ${catalog.error}`,
    };
  }
  if (catalog.repositories.length === 0) {
    return {
      status: "unresolved",
      message: "No authorized repositories are available in this session.",
    };
  }
  if (requested === "") return { status: "empty", message: "" };

  const canonical = catalog.repositories.find((repository) => repository.id === requested);
  if (canonical) return { status: "resolved", message: "", repository: canonical };

  if (catalog.completeness === "truncated") {
    return {
      status: "unresolved",
      message: `Repository ${requested} cannot be resolved from this incomplete authorized session catalog. Authorization cannot be determined; choose an explicit canonical repository ID.`,
    };
  }

  const aliases = catalog.repositories.filter(
    (repository) => repository.name === requested || repository.repoSlug === requested,
  );
  if (aliases.length === 1 && aliases[0]) {
    return { status: "resolved", message: "", repository: aliases[0] };
  }
  if (aliases.length > 1) {
    return {
      status: "unresolved",
      message: `Repository label ${requested} matches multiple authorized repositories. Choose one explicitly.`,
    };
  }
  return {
    status: "unresolved",
    message: `Repository ${requested} is not present in this authorized session catalog.`,
  };
}
