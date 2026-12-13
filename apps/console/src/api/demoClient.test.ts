import { loadCICDDeployments, loadCICDRuns } from "./cicdReadModels";
import {
  loadCICDRunCorrelationInventory,
  loadCICDRunCorrelationReview,
} from "./cicdRunCorrelations";
import { loadCloudInventory } from "./cloudInventory";
import { loadCloudResources } from "./cloudResources";
import { loadCloudResourceSummary } from "./cloudResourceSummary";
import { createDemoApiClient } from "./demoClient";
import { demoRepositories } from "./demoFixtures";
import { loadImpactReview } from "./impactReview";
import { loadTerraformModules, loadTerraformProviders } from "./terraformCatalog";
import { loadVulnerabilityDetail, loadVulnerabilityImpactFindingsPage } from "./vulnerability";

describe("demoClient", () => {
  it("returns checkout demo evidence for the supported impact scope", async () => {
    const client = createDemoApiClient();

    const env = await client.post<Record<string, unknown>>(
      "/api/v0/impact/trace-deployment-chain",
      { max_depth: 4, service_name: "checkout-service" },
    );

    expect(env.error).toBeNull();
    expect(env.data?.story).toBe(
      "Demo fixture traces checkout-service from repository workflow to image, workload, and cloud resources.",
    );
    expect(env.truth?.basis).toBe("demo_fixture");
    expect(env.truth?.profile).toBe("demo_fixture");
  });

  it("serves demo change-surface symbols in the wire shape the impact loader reads", async () => {
    const review = await loadImpactReview(createDemoApiClient(), {
      environment: "prod-us-east-1",
      target: "checkout-service",
      targetKind: "service",
    });

    expect(review.changeSurface.status).toBe("ready");
    if (review.changeSurface.status !== "ready") return;
    expect(review.changeSurface.data.codeSurface.symbols).toEqual([
      expect.objectContaining({
        name: "createCheckout",
        path: "src/checkout.ts",
        repoId: "repository:checkout-service",
        type: "function",
      }),
    ]);
  });

  it("rejects impact scopes outside the demo fixture corpus", async () => {
    const client = createDemoApiClient();

    const env = await client.post<Record<string, unknown>>(
      "/api/v0/impact/trace-deployment-chain",
      { max_depth: 4, service_name: "other-service" },
    );

    expect(env.data).toBeNull();
    expect(env.error?.code).toBe("demo_fixture_scope_not_covered");
  });

  it("rejects runtime drift scopes outside the demo fixture corpus", async () => {
    const client = createDemoApiClient();

    const env = await client.post<Record<string, unknown>>("/api/v0/aws/runtime-drift/findings", {
      account_id: "other-account",
      limit: 50,
      offset: 0,
      region: "us-east-1",
      scope_id: "aws:demo-account",
    });

    expect(env.data).toBeNull();
    expect(env.error?.code).toBe("demo_fixture_scope_not_covered");
  });

  it("rejects CI/CD query scopes outside the demo fixture corpus", async () => {
    const client = createDemoApiClient();

    const env = await client.get<Record<string, unknown>>(
      "/api/v0/ci-cd/run-correlations?repository_id=repository:other&environment=prod&limit=25",
    );

    expect(env.data).toBeNull();
    expect(env.error?.code).toBe("demo_fixture_scope_not_covered");
  });

  it("serves wire-faithful demo CI/CD correlations, grouped inventory, runs, and deployments", async () => {
    const client = createDemoApiClient();

    const review = await loadCICDRunCorrelationReview(client, {
      environment: "prod",
      repositoryId: "repository:checkout-service",
    });
    expect(review.count.status).toBe("ready");
    expect(review.inventory.status).toBe("ready");
    expect(review.list.status).toBe("ready");
    if (review.count.status === "ready") {
      expect(review.count.data.byOutcome).toEqual({ derived: 1, exact: 2 });
    }
    if (review.list.status === "ready") {
      expect(review.list.data.correlations[0]?.environmentEvidence).toBe("deploy_event");
      expect(review.list.data.collectorReadiness?.readinessState).toBe("ready_with_results");
    }

    const envInventory = await loadCICDRunCorrelationInventory(client, {
      environment: "prod",
      inventoryGroup: "environment",
      inventoryLimit: 1,
      inventoryOffset: 0,
      repositoryId: "repository:checkout-service",
    });
    expect(envInventory.status).toBe("ready");
    if (envInventory.status === "ready") {
      expect(envInventory.data.groupBy).toBe("environment");
      expect(envInventory.data.buckets).toEqual([
        { count: 2, dimension: "environment", value: "prod" },
      ]);
      expect(envInventory.data.truncated).toBe(true);
      expect(envInventory.data.nextOffset).toBe(1);
    }

    const runsPage1 = await loadCICDRuns(client, { limit: 2 });
    expect(runsPage1.runs).toHaveLength(2);
    expect(runsPage1.truncated).toBe(true);
    expect(runsPage1.nextCursor).toBe("2");
    expect(runsPage1.truth?.capability).toBe("ci_cd.runs.list");
    const runsPage2 = await loadCICDRuns(client, {
      cursor: runsPage1.nextCursor ?? undefined,
      limit: 2,
    });
    expect(runsPage2.runs).toHaveLength(1);
    expect(runsPage2.truncated).toBe(false);

    const prodDeployments = await loadCICDDeployments(client, {
      environment: "prod",
      limit: 25,
    });
    expect(prodDeployments.deployments).toHaveLength(1);
    expect(prodDeployments.deployments[0]).toMatchObject({
      deploymentId: "dep-9001",
      environment: "prod",
      productionEnvironment: true,
      repositoryId: "repository:checkout-service",
    });
    expect(prodDeployments.truth?.capability).toBe("ci_cd.deployments.list");
  });

  it("serves a wire-shaped live operations board fixture (issue #5137)", async () => {
    const client = createDemoApiClient();

    const env = await client.get<Record<string, unknown>>("/api/v0/status/operations?limit=25");

    expect(env.error).toBeNull();
    expect(env.truth?.capability).toBe("operations.status");
    expect(env.truth?.basis).toBe("demo_fixture");
    expect(Array.isArray(env.data?.collectors)).toBe(true);
    expect(Array.isArray(env.data?.live_activity)).toBe(true);
    const rows = env.data?.live_activity as readonly Record<string, unknown>[];
    const firstRow = rows[0];
    // source_display is the operator-facing repo name (#5137 follow-up),
    // distinct from the opaque source_key the live backend stores.
    expect(firstRow?.source_display).toBe("acme/checkout-service");
    expect(firstRow?.source_key).not.toBe(firstRow?.source_display);
    // generation_state (#5138): the demo fixture carries one retrying row
    // from a superseded generation to demo the console's dimmed/badged
    // rendering, alongside ordinary "active" rows.
    expect(firstRow?.generation_state).toBe("active");
    expect(rows.some((row) => row.generation_state === "stale")).toBe(true);
  });

  // #5171 regression: a repository-scope row's source_key must resolve to a
  // repository catalog id the demo corpus actually covers -- otherwise the
  // "Now processing" repo label's link (repositorySourceHref in
  // operationsBoard.ts) lands on an uncovered demo repository page instead of
  // one with real freshness data. The live backend's source_key IS the
  // repository catalog id for a repository scope, so the demo fixture must
  // mirror that identity, not invent an unrelated opaque value.
  it("keys every repository-scope live_activity row's source_key to a demo repository id", async () => {
    const client = createDemoApiClient();

    const env = await client.get<Record<string, unknown>>("/api/v0/status/operations?limit=25");

    const rows = env.data?.live_activity as readonly Record<string, unknown>[];
    const demoRepoIds = new Set(demoRepositories.map((repo) => repo.id));
    const repositoryScopeRows = rows.filter((row) => row.scope_kind === "repository");
    expect(repositoryScopeRows.length).toBeGreaterThan(0);
    for (const row of repositoryScopeRows) {
      expect(demoRepoIds.has(row.source_key as string)).toBe(true);
    }
    expect(rows.map((row) => row.source_key)).toEqual([
      "repository:checkout-service",
      "repository:payments-api",
      "repository:checkout-service",
    ]);
  });

  // domain_backlogs (#5172 cold-review P2-2): the demo fixture's queue and
  // live_activity already show a busy board (outstanding=16, a running row,
  // a claimed row, a stale retrying row, one dead-lettered item). Before this
  // fix domain_backlogs was absent, so the "Top domain backlogs" panel
  // rendered its empty "pipeline idle" state right next to that visibly busy
  // board -- a false-idle read. These rows must stay coherent with that
  // picture, not just present.
  it("serves domain_backlogs rows coherent with the live_activity/queue picture (issue #5172)", async () => {
    const client = createDemoApiClient();

    const env = await client.get<Record<string, unknown>>("/api/v0/status/operations?limit=25");

    expect(env.error).toBeNull();
    const rows = env.data?.domain_backlogs as readonly Record<string, unknown>[];
    expect(Array.isArray(rows)).toBe(true);
    expect(rows.length).toBeGreaterThan(0);
    // Same two repository domains the live_activity fixture uses -- not an
    // unrelated demo-only domain -- and server-sorted outstanding desc.
    expect(rows.map((row) => row.domain)).toEqual([
      "repository:checkout-service",
      "repository:payments-api",
    ]);
    // outstanding sums to the queue's outstanding total, and dead_letter
    // sums to the queue's dead_letter total, so the panel and the rest of
    // the board never disagree about how much work is backlogged.
    const queue = env.data?.queue as Record<string, number>;
    const outstandingSum = rows.reduce((sum, row) => sum + (row.outstanding as number), 0);
    const deadLetterSum = rows.reduce((sum, row) => sum + (row.dead_letter as number), 0);
    expect(outstandingSum).toBe(queue.outstanding);
    expect(deadLetterSum).toBe(queue.dead_letter);
    // checkout-service is the domain carrying the dead-lettered item and the
    // oldest outstanding age (its stale retrying row, wi-demo-3).
    expect(rows[0]).toMatchObject({
      domain: "repository:checkout-service",
      dead_letter: 1,
      oldest_age: 360,
    });
  });

  it("serves a wire-shaped current freshness fixture for checkout-service (issue #5143)", async () => {
    const client = createDemoApiClient();

    const env = await client.get<Record<string, unknown>>(
      "/api/v0/repositories/repository%3Acheckout-service/freshness",
    );

    expect(env.error).toBeNull();
    expect(env.truth?.basis).toBe("demo_fixture");
    expect(env.data?.verdict).toBe("current");
    expect(env.data?.observed_commit).not.toBe("");
    expect(env.data?.stages).toEqual({
      collected: true,
      reduced: true,
      projected: true,
      materialized: true,
    });
  });

  it("serves a wire-shaped building freshness fixture for payments-api (issue #5143)", async () => {
    const client = createDemoApiClient();

    const env = await client.get<Record<string, unknown>>(
      "/api/v0/repositories/repository%3Apayments-api/freshness",
    );

    expect(env.data?.verdict).toBe("building");
    expect(Array.isArray(env.data?.outstanding_by_stage)).toBe(true);
    expect((env.data?.outstanding_by_stage as readonly Record<string, unknown>[])[0]?.stage).toBe(
      "project",
    );
  });

  it("serves a wire-shaped unobserved freshness fixture for repos outside the demo corpus (issue #5143)", async () => {
    const client = createDemoApiClient();

    const env = await client.get<Record<string, unknown>>(
      "/api/v0/repositories/repository%3Alegacy-batch/freshness",
    );

    expect(env.data?.verdict).toBe("unobserved");
    expect(env.data?.observed_commit).toBe("");
    expect(env.data?.unobserved_push).not.toBeNull();
  });

  it("serves a demo ecosystem dependency graph for the default Dependencies tab", async () => {
    const client = createDemoApiClient();

    const env = await client.get<{
      scope: string;
      repositories: { id: string; name: string; edges: { target_id: string }[] }[];
    }>("/api/v0/ecosystem/dependency-graph?scope=connected&include_summaries=true");

    expect(env.error).toBeNull();
    expect(env.data?.scope).toBe("connected");
    const ids = new Set(demoRepositories.map((repo) => repo.id));
    expect(env.data?.repositories.map((repo) => repo.id).every((id) => ids.has(id))).toBe(true);
    const edgeTargets = env.data?.repositories.flatMap((repo) =>
      repo.edges.map((e) => e.target_id),
    );
    expect(edgeTargets?.length).toBeGreaterThan(0);
    expect(edgeTargets?.every((id) => ids.has(id))).toBe(true);

    const platform = await client.get<{ scope: string; repositories: unknown[] }>(
      "/api/v0/ecosystem/dependency-graph?scope=platform&include_summaries=true",
    );
    expect(platform.data?.scope).toBe("platform");
    expect(platform.data?.repositories).toEqual([]);
  });

  it("serves enriched cloud resources with IaC ownership for the Cloud workbench", async () => {
    const page = await loadCloudResources(createDemoApiClient(), { limit: 50 });

    expect(page.rows).toHaveLength(4);
    expect(page.rows.find((row) => row.name === "aws_s3_bucket.assets")).toMatchObject({
      managementOrigin: "declared",
      owningRepoId: "repository:checkout-service",
      terraformStateAddress: "module.checkout.aws_s3_bucket.assets",
      attributes: { encryption: "aws:kms", versioning: "true" },
    });
    const ids = new Set(demoRepositories.map((repo) => repo.id));
    expect(
      page.rows.filter((row) => row.owningRepoId !== "").every((row) => ids.has(row.owningRepoId)),
    ).toBe(true);
  });

  it("applies the extended cloud resource filters in demo mode", async () => {
    const client = createDemoApiClient();

    const observed = await loadCloudResources(client, { limit: 50, managementOrigin: "observed" });
    expect(observed.rows.map((row) => row.resourceType)).toEqual(["aws_iam_role"]);
    const owned = await loadCloudResources(client, {
      limit: 50,
      owningRepoId: "repository:checkout-service",
    });
    expect(owned.rows).toHaveLength(3);
    const searched = await loadCloudResources(client, { limit: 50, q: "checkout-sg" });
    expect(searched.rows.map((row) => row.resourceType)).toEqual(["aws_security_group"]);
    const byServiceKindQuery = await loadCloudResources(client, {
      limit: 50,
      q: "elasticloadbalancing",
    });
    expect(byServiceKindQuery.rows.map((row) => row.resourceType)).toEqual(["aws_lb"]);
    const byServiceKind = await loadCloudResources(client, { limit: 50, serviceKind: "s3" });
    expect(byServiceKind.rows.map((row) => row.resourceType)).toEqual(["aws_s3_bucket"]);
    const byState = await loadCloudResources(client, { limit: 50, state: "unmanaged" });
    expect(byState.rows.map((row) => row.resourceType)).toEqual(["aws_iam_role"]);
  });

  it("serves grouped cloud resource summaries for the active filter scope", async () => {
    const client = createDemoApiClient();

    const byType = await loadCloudResourceSummary(client, { groupBy: "resource_type" });
    expect(byType.total).toBe(4);
    expect(byType.groups).toHaveLength(4);
    expect(byType.truncated).toBe(false);
    const byOrigin = await loadCloudResourceSummary(client, {
      groupBy: "management_origin",
      owningRepoId: "repository:checkout-service",
    });
    expect(byOrigin.total).toBe(3);
    expect(byOrigin.groups).toEqual([
      { key: "declared", count: 2 },
      { key: "applied", count: 1 },
    ]);
    for (const groupBy of ["bogus", "constructor", "toString"]) {
      await expect(
        client.get(`/api/v0/cloud/resources/summary?group_by=${groupBy}`),
      ).resolves.toMatchObject({ error: { code: "demo_fixture_scope_not_covered" } });
    }
  });

  it("filters, validates aliases, and pages the demo canonical inventory", async () => {
    const client = createDemoApiClient();
    const observed = await loadCloudInventory(client, {
      limit: 50,
      managementOrigin: "observed",
    });
    expect(observed.rows.map((row) => row.sourceState)).toEqual(["observed_only"]);

    const first = await loadCloudInventory(client, { limit: 2 });
    expect(first.rows).toHaveLength(2);
    expect(first.truncated).toBe(true);
    expect(first.nextCursor).toBe("2");
    const second = await loadCloudInventory(client, { limit: 2, cursor: first.nextCursor });
    expect(second.rows).toHaveLength(2);
    expect(second.truncated).toBe(false);

    const gcpScoped = await loadCloudInventory(client, {
      limit: 50,
      provider: "gcp",
      projectId: "demo-proj",
    });
    expect(gcpScoped.rows).toEqual([]);

    const missingProvider = await client.get("/api/v0/cloud/inventory?account_id=demo-account");
    expect(missingProvider.error?.message).toContain("account_id requires provider");
    const mismatchProvider = await client.get(
      "/api/v0/cloud/inventory?provider=gcp&account_id=demo-account",
    );
    expect(mismatchProvider.error?.message).toContain(
      "account_id requires provider=aws or cloudflare",
    );
  });

  it("serves the Terraform provider and module catalogs through the real loaders", async () => {
    const client = createDemoApiClient();

    const providers = await loadTerraformProviders(client, { groupBy: "provider_source" });
    expect(providers.groupBy).toBe("provider_source");
    expect(providers.groups.map((group) => group.providerSource)).toContain(
      "registry.terraform.io/hashicorp/aws",
    );
    expect(providers.truth?.capability).toBe("terraform_catalog.providers.list");

    const skew = await loadTerraformModules(client, { versionBelow: "5" });
    expect(skew.rows.map((row) => row.rawVersion)).toEqual(["v2.3.0", "v1.9.4", "4.2"]);
    expect(skew.excluded.total).toBeGreaterThan(0);
    expect(skew.partialReasons).toContain("terraform_module_range_specs_excluded");
  });

  it("rejects an invalid catalog request instead of serving rows", async () => {
    const env = await createDemoApiClient().get<Record<string, unknown>>(
      "/api/v0/terraform/providers?version_below=5&major_below=4",
    );
    expect(env.data).toBeNull();
    expect(env.error?.message).toBe("send major_below or version_below, not both");
  });

  it("serves wire-shaped demo vulnerability detail and advisory-scoped impact findings", async () => {
    const client = createDemoApiClient();
    const detail = await loadVulnerabilityDetail(client, "CVE-2025-55182");
    expect(detail.provenance).toBe("live");
    expect(detail.kev).toBe(true);
    expect(detail.packages[0]?.name).toBe("pkg:npm/react-server-dom");
    expect(detail.sourceDisagreements).toHaveLength(1);

    const missing = await loadVulnerabilityDetail(client, "CVE-1999-99999");
    expect(missing.provenance).toBe("unavailable");
    expect(missing.errorDetail).toContain("not_found");

    const findings = await loadVulnerabilityImpactFindingsPage(client, "CVE-2025-55182", {
      limit: 1,
    });
    expect(findings.rows).toHaveLength(1);
    expect(findings.truncated).toBe(true);
    expect(findings.nextCursor).toBe("imp-demo-1");
  });
});
