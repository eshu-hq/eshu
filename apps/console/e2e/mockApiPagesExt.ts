// mockApiPagesExt.ts — Overflow handlers for page-level API mocks.
//
// Called from mockApiPages.ts after the primary page handlers are checked.
// Covers: exposure path, code, repo, freshness, admin, ask, SBOM, and misc.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import { handleWorkspaceStoryRoute } from "./mockApiWorkspace.ts";

export async function handlePageRouteExt(
  route: Route,
  path: string,
  method: string,
): Promise<boolean> {
  if (await handleWorkspaceStoryRoute(route, path, method)) return true;

  // ── Page-level: incident fleet & context ──
  if (method === "GET" && (path === "/api/v0/incidents" || path.startsWith("/api/v0/incidents?"))) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            incidents: [],
            count: 0,
            limit: 50,
            truncated: false,
            pagination: { mode: "cursor", returned: 0, limit: 50, has_more: false },
          },
          "incidents.list",
        ),
      ),
    });
    return true;
  }
  if (method === "GET" && path.includes("/incidents/services")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            services: [],
            count: 0,
            limit: 50,
            truncated: false,
            pagination: { mode: "cursor", returned: 0, limit: 50, has_more: false },
          },
          "incidents.services",
        ),
      ),
    });
    return true;
  }
  if (method === "GET" && path.includes("/incidents/escalation-policies")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            escalation_policies: [],
            count: 0,
            limit: 50,
            truncated: false,
            pagination: { mode: "cursor", returned: 0, limit: 50, has_more: false },
          },
          "incidents.escalation_policies",
        ),
      ),
    });
    return true;
  }
  if (method === "GET" && path.includes("/incidents/oncall")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            schedules: [],
            count: 0,
            limit: 50,
            truncated: false,
            pagination: { mode: "cursor", returned: 0, limit: 50, has_more: false },
          },
          "incidents.oncall",
        ),
      ),
    });
    return true;
  }
  if (method === "GET" && path.includes("/incidents/")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            incident_id: "INC-12345",
            title: "Latency spike in checkout-service",
            status: "investigating",
            services: ["checkout-service"],
            timeline: [],
          },
          "incidents.context",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: admin endpoints ──
  if (
    path.includes("/auth/admin/") ||
    path.includes("/auth/profile") ||
    path.includes("/auth/sessions") ||
    path.includes("/auth/local/")
  ) {
    const data = path.includes("audit") ? { events: [], summary: { total: 0 } } : [];
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope(data, "admin.read")),
    });
    return true;
  }

  // ── Page-level: live evidence bundle (issue #4045, Admin > Evidence
  // bundle panel). Not under /auth/admin/, so it needs its own handler — the
  // block above would otherwise leave it to the mockApi.ts fallback, which
  // returns `data: null` and trips unwrapEnvelope's "missing data or truth"
  // error on every /admin page render.
  if (method === "GET" && path === "/api/v0/evidence/bundle") {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            schema_version: "evidence_bundle.v1",
            bundle_id: "sha256:e2e-mock",
            identity: { scope_id: "stack", profile: "e2e", created_at: new Date().toISOString() },
            redaction: { profile: "default", rules: ["screened_private_endpoints"] },
            contents: {
              pipeline_state: {
                repository_count: 5,
                health_state: "healthy",
                queue: {
                  total: 0,
                  outstanding: 0,
                  overdue_claims: 0,
                  oldest_outstanding_age_seconds: 0,
                  pending: 0,
                  in_flight: 0,
                  retrying: 0,
                  succeeded: 0,
                  failed: 0,
                  dead_letter: 0,
                },
                queue_blocked_count: 0,
              },
              semantic_provider_state: { state: "unavailable", provider_configured: false },
            },
            missing_evidence: [],
            validation: { status: "passed", checks: ["schema", "redaction"] },
          },
          "evidence.bundle",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: exposure path ──
  if (method === "POST" && path.includes("/impact/trace-exposure-path")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            target: "checkout-service",
            paths: [
              { path: ["internet", "aws_lb.frontend", "checkout-service"], severity: "high" },
            ],
          },
          "impact.exposure_path",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: repo source / stats / story ──
  if (
    path.includes("/repositories/") &&
    (path.endsWith("/stats") ||
      path.endsWith("/story") ||
      path.endsWith("/context") ||
      path.endsWith("/source"))
  ) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            coverage: { source_backend: "e2e_mock" },
            entity_count: 42,
            entity_types: ["service", "workload"],
            story: { entries: [] },
            files: [{ path: "src/index.ts", language: "TypeScript", lines: 42 }],
          },
          "repositories.detail",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: work items evidence ──
  if (method === "POST" && path.includes("/evidence/work-items")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope({ items: [] }, "evidence.work_items")),
    });
    return true;
  }

  // ── Page-level: investigation POST fallback ──
  // The deployable-unit packet is a GET served by mockApiImpact.ts.
  if (method === "POST" && path.includes("/investigations/")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            entity_id: "checkout-service",
            summary: "Checkout service investigation",
            sections: [],
          },
          "investigations.packet",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: ask endpoint ──
  if (path.includes("/ask") || path.includes("/answer-narration")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            answer: "This is a mock answer from the e2e test harness.",
            sources: [],
          },
          "ask.answer",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: code imports investigate ──
  if (method === "POST" && path.includes("/code/imports/investigate")) {
    let body: Record<string, unknown> = {};
    try {
      body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
    } catch {
      body = {};
    }
    const repoId =
      typeof body.repo_id === "string" && body.repo_id.trim() !== ""
        ? body.repo_id.trim()
        : "repository:checkout-service";
    const repoName = repoId.replace(/^repository:/, "") || "checkout-service";
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            count: 1,
            cycles: [
              {
                back_edge_line_number: 9,
                cycle_edges: [
                  {
                    line_number: 4,
                    relationship_type: "IMPORTS",
                    source_file: "src/checkout/cart.ts",
                    source_module: "checkout/cart",
                    target_file: "src/checkout/pricing.ts",
                    target_module: "checkout/pricing",
                  },
                  {
                    line_number: 9,
                    relationship_type: "IMPORTS",
                    source_file: "src/checkout/pricing.ts",
                    source_module: "checkout/pricing",
                    target_file: "src/checkout/cart.ts",
                    target_module: "checkout/cart",
                  },
                ],
                cycle_path: [
                  "src/checkout/cart.ts",
                  "src/checkout/pricing.ts",
                  "src/checkout/cart.ts",
                ],
                relationship_type: "IMPORTS",
                repo_id: repoId,
                repo_name: repoName,
                source_file: "src/checkout/cart.ts",
                source_line_number: 4,
                source_module: "checkout/cart",
                target_file: "src/checkout/pricing.ts",
                target_module: "checkout/pricing",
              },
            ],
            has_more: false,
            next_offset: null,
            truncated: false,
          },
          "code.imports",
        ),
      ),
    });
    return true;
  }

  // ── Page-level: code topics investigate ──
  if (method === "POST" && path.includes("/code/topics/investigate")) {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope({ topics: [] }, "code.topics")),
    });
    return true;
  }

  // ── Page-level: entities resolve ──
  if (method === "GET" && path === "/api/v0/entities/resolve") {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope({ entities: [] }, "entities.resolve")),
    });
    return true;
  }
  // POST /api/v0/entities/resolve is served by mockApiEntityWorkbench.ts
  // with Go's paging contract (#12816).

  // ── Page-level: semantic search ──
  if (method === "POST" && path.includes("/search/semantic")) {
    // postDataJSON() is synchronous (returns null|Serializable, not a
    // Promise) — no .catch() to chain, so guard with try/catch instead.
    let body: Record<string, unknown> = {};
    try {
      body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
    } catch {
      body = {};
    }
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(
          {
            query: typeof body?.query === "string" ? body.query : "",
            repo_id: typeof body?.repo_id === "string" ? body.repo_id : "",
            mode: "hybrid",
            search_mode: "hybrid",
            limit: 20,
            timeout_ms: 8000,
            results: [
              {
                rank: 1,
                score: 0.87,
                search_method: "hybrid",
                document: {
                  id: "doc-1",
                  repo_id: "acme/checkout-service",
                  source_kind: "repository_file",
                  title: "retry.go",
                  path: "internal/checkout/retry.go",
                  context_text: "Implements exponential backoff for checkout retries.",
                  labels: ["language:go"],
                  updated_at: "2026-06-01T00:00:00Z",
                },
                truth_scope: { level: "derived", basis: "content_index" },
                freshness: { state: "fresh" },
              },
            ],
            truncated: false,
            indexed_document_count: 512,
            corpus_limit: 1000,
            corpus_may_be_truncated: false,
            retrieval_state: "ready",
            facets: { languages: { go: 1 } },
          },
          "search.semantic",
        ),
      ),
    });
    return true;
  }

  return false;
}
