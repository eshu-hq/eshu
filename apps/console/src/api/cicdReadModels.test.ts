import { loadCICDDeployments, loadCICDRuns } from "./cicdReadModels";
import { EshuApiClient } from "./client";
import { inspectionRequest } from "../test/inspectionRequest";

describe("ci/cd read-model loaders", () => {
  it("loads workflow runs with normalized fields, bounded limit, and cursor", async () => {
    const calls: string[] = [];
    const client = new EshuApiClient({
      baseUrl: "http://localhost:8080",
      fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const request = inspectionRequest(input, init);
        const url = new URL(request.url);
        calls.push(`${url.pathname}${url.search}`);
        return Response.json({
          data: {
            count: 1,
            limit: 200,
            next_cursor: "opaque-run-cursor",
            runs: [
              {
                actor: "release-bot",
                branch: "main",
                commit_sha: "abc123def456",
                environment: "prod",
                event: "push",
                fact_id: "fact:run:1234",
                observed_at: "2026-04-02T14:21:00Z",
                provider: "github_actions",
                provider_repository_id: "sample/checkout-service",
                provider_updated_at: "2026-04-02T14:20:45Z",
                repository_id: "repository:checkout-service",
                result: "success",
                run_attempt: "1",
                run_id: "1234",
                run_number: "418",
                scope_id: "scope:github:sample",
                started_at: "2026-04-02T14:15:00Z",
                status: "completed",
                triggering_actor: "ada",
                url: "https://github.example.test/sample/checkout-service/actions/runs/1234",
                workflow_id: "wf-deploy",
                workflow_name: "Build and Deploy",
                workflow_path: ".github/workflows/deploy.yml",
              },
            ],
            truncated: true,
          },
          error: null,
          truth: truthEnvelope("ci_cd.runs.list"),
        });
      },
    });

    const page = await loadCICDRuns(client, {
      branch: "main",
      commitSha: "abc123def456",
      cursor: "prev-cursor",
      environment: "prod",
      limit: 500,
      provider: "github_actions",
      repositoryId: "repository:checkout-service",
      scopeId: "scope:github:sample",
      status: "completed",
      workflowName: "Build and Deploy",
    });

    expect(calls).toEqual([
      "/api/v0/ci-cd/runs?repository_id=repository%3Acheckout-service&workflow_name=Build+and+Deploy&commit_sha=abc123def456&branch=main&environment=prod&status=completed&provider=github_actions&scope_id=scope%3Agithub%3Asample&cursor=prev-cursor&limit=200",
    ]);
    expect(page.count).toBe(1);
    expect(page.truncated).toBe(true);
    expect(page.nextCursor).toBe("opaque-run-cursor");
    expect(page.truth?.capability).toBe("ci_cd.runs.list");
    expect(page.runs[0]).toMatchObject({
      actor: "release-bot",
      branch: "main",
      commitSha: "abc123def456",
      environment: "prod",
      provider: "github_actions",
      repositoryId: "repository:checkout-service",
      result: "success",
      runAttempt: "1",
      runId: "1234",
      runNumber: "418",
      status: "completed",
      triggeringActor: "ada",
      workflowName: "Build and Deploy",
      workflowPath: ".github/workflows/deploy.yml",
    });
  });

  it("loads deployments with normalized booleans, URLs, and cursor", async () => {
    const calls: string[] = [];
    const client = new EshuApiClient({
      baseUrl: "http://localhost:8080",
      fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const request = inspectionRequest(input, init);
        const url = new URL(request.url);
        calls.push(`${url.pathname}${url.search}`);
        return Response.json({
          data: {
            count: 1,
            deployments: [
              {
                branch: "main",
                commit_sha: "abc123def456",
                deployment_id: "dep-9001",
                environment: "prod",
                environment_url: "https://checkout.example.test",
                fact_id: "fact:deploy:9001",
                log_url: "https://github.example.test/sample/checkout-service/deployments/9001",
                observed_at: "2026-04-02T14:22:00Z",
                original_environment: "production",
                production_environment: true,
                provider: "github_actions",
                provider_created_at: "2026-04-02T14:21:10Z",
                provider_updated_at: "2026-04-02T14:21:55Z",
                repository_id: "repository:checkout-service",
                scope_id: "scope:github:sample",
                status: "success",
                status_id: "dep-status-9001-2",
                task: "deploy",
                transient_environment: false,
              },
            ],
            limit: 25,
            truncated: false,
          },
          error: null,
          truth: truthEnvelope("ci_cd.deployments.list"),
        });
      },
    });

    const page = await loadCICDDeployments(client, {
      environment: "prod",
      repositoryId: "repository:checkout-service",
    });

    expect(calls).toEqual([
      "/api/v0/ci-cd/deployments?repository_id=repository%3Acheckout-service&environment=prod&limit=25",
    ]);
    expect(page.count).toBe(1);
    expect(page.nextCursor).toBeNull();
    expect(page.deployments[0]).toMatchObject({
      deploymentId: "dep-9001",
      environment: "prod",
      environmentUrl: "https://checkout.example.test",
      logUrl: "https://github.example.test/sample/checkout-service/deployments/9001",
      originalEnvironment: "production",
      productionEnvironment: true,
      status: "success",
      statusId: "dep-status-9001-2",
      task: "deploy",
      transientEnvironment: false,
    });
  });

  it("classifies 501, 503, and envelope errors with error codes", async () => {
    const client501 = new EshuApiClient({
      baseUrl: "http://localhost:8080",
      fetcher: async (): Promise<Response> =>
        Response.json(
          {
            data: null,
            error: {
              code: "unsupported_capability",
              message: "CI/CD runs and deployments require the Postgres read-model store",
            },
            truth: null,
          },
          { status: 501 },
        ),
    });
    await expect(loadCICDRuns(client501, {})).rejects.toThrow(
      /not supported by active query profile.*unsupported_capability/i,
    );

    const client503 = new EshuApiClient({
      baseUrl: "http://localhost:8080",
      fetcher: async (): Promise<Response> =>
        Response.json(
          {
            data: null,
            error: {
              code: "backend_unavailable",
              message: "Postgres read-model store is offline",
            },
            truth: null,
          },
          { status: 503 },
        ),
    });
    await expect(loadCICDDeployments(client503, {})).rejects.toThrow(
      /currently unavailable.*backend_unavailable/i,
    );

    const clientEnvelopeError = new EshuApiClient({
      baseUrl: "http://localhost:8080",
      fetcher: async (): Promise<Response> =>
        Response.json({
          data: null,
          error: {
            code: "invalid_argument",
            message: "cursor is invalid",
          },
          truth: null,
        }),
    });
    await expect(loadCICDRuns(clientEnvelopeError, { cursor: "bad" })).rejects.toThrow(
      /\[invalid_argument\] cursor is invalid/,
    );
  });
});

function truthEnvelope(capability: string) {
  return {
    basis: "semantic_facts",
    capability,
    freshness: { state: "fresh" },
    level: "exact",
    profile: "local_authoritative",
  };
}
