// mockApiRepositories.ts — Playwright mock for the repository reads the
// console shell and the /repositories workbench issue (#12804):
//   GET /api/v0/repositories (boot catalog; limit/offset paged), the language
//   inventory and by-language drilldown, manifest dependencies, and the
//   per-repository tree/content/branches/coverage/context/
//   deployed-infrastructure reads.
// Delegates to the same wire-faithful responder the demo router uses
// (src/api/demoRepositoryWorkbench.ts), so both doubles honour each route's
// Go paging contract and last-page signals. Fixtures are synthetic.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  isRepositoryWorkbenchPath,
  repositoryWorkbenchResponse,
} from "../src/api/demoRepositoryWorkbench.ts";

export const E2E_REPOSITORIES: readonly Record<string, unknown>[] = [
  {
    id: "repository:checkout-service",
    name: "checkout-service",
    repo_slug: "sample/checkout-service",
    remote_url: "https://git.example.test/sample/checkout-service",
    is_dependency: false,
    group_key: "sample",
    group_source: "e2e_mock",
    group_truth: "exact",
    group_kind: "product",
    group_reason: "E2E mock fixture",
  },
  {
    id: "repository:payments-api",
    name: "payments-api",
    repo_slug: "sample/payments-api",
    remote_url: "https://git.example.test/sample/payments-api",
    is_dependency: false,
    group_key: "sample",
    group_source: "e2e_mock",
    group_truth: "exact",
    group_kind: "product",
    group_reason: "E2E mock fixture",
  },
  {
    id: "repository:ledger-service",
    name: "ledger-service",
    repo_slug: "sample/ledger-service",
    remote_url: "https://git.example.test/sample/ledger-service",
    is_dependency: false,
    group_key: "sample",
    group_source: "e2e_mock",
    group_truth: "exact",
    group_kind: "product",
    group_reason: "E2E mock fixture",
  },
  {
    id: "repository:lib-common",
    name: "lib-common",
    repo_slug: "sample/lib-common",
    remote_url: "https://git.example.test/sample/lib-common",
    is_dependency: false,
    group_key: "sample",
    group_source: "e2e_mock",
    group_truth: "exact",
    group_kind: "product",
    group_reason: "E2E mock fixture",
  },
  {
    id: "repository:infra-config",
    name: "infra-config",
    repo_slug: "sample/infra-config",
    remote_url: "https://git.example.test/sample/infra-config",
    is_dependency: false,
    group_key: "sample",
    group_source: "e2e_mock",
    group_truth: "exact",
    group_kind: "product",
    group_reason: "E2E mock fixture",
  },
  {
    id: "repository:frontend-app",
    name: "frontend-app",
    repo_slug: "sample/frontend-app",
    remote_url: "https://git.example.test/sample/frontend-app",
    is_dependency: false,
    group_key: "sample",
    group_source: "e2e_mock",
    group_truth: "exact",
    group_kind: "product",
    group_reason: "E2E mock fixture",
  },
];

/** Fulfills the repository workbench reads; returns false for anything else. */
export async function handleRepositoriesRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  if (method !== "GET" || !isRepositoryWorkbenchPath(path)) return false;
  const result = repositoryWorkbenchResponse(path, params, E2E_REPOSITORIES);
  if (result === null) return false;
  await route.fulfill({
    status: result.status,
    contentType: "application/json",
    body: JSON.stringify(
      result.status === 200
        ? envelope(result.data, result.capability)
        : envelope(null, result.capability, { code: result.code, message: result.message }),
    ),
  });
  return true;
}
