// mockApiRepositories.ts — Playwright mock for the console boot read
// GET /api/v0/repositories (the repository list every page shell loads).
// Split out of mockApi.ts so that file stays under the line cap; behavior and
// route order are unchanged (mockApi.ts calls it where the inline block was).

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";

/** Fulfills GET /api/v0/repositories; returns false for any other request. */
export async function handleRepositoriesRoute(
  route: Route,
  path: string,
  method: string,
): Promise<boolean> {
  if (method !== "GET" || path !== "/api/v0/repositories") return false;
  await route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify(
      envelope(
        {
          repositories: [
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
          ],
        },
        "repositories.list",
      ),
    ),
  });
  return true;
}
