import { demoReplatformingFindings } from "./demoReplatformingData";
import {
  demoReplatformingResponse,
  replatformingWireResponse,
  type ReplatformingWireOutcome,
} from "./demoReplatformingFixtures";

const none = new URLSearchParams();
const account = { account_id: "123456789012" };

function data(outcome: ReplatformingWireOutcome | null): Record<string, unknown> {
  if (outcome === null || !outcome.ok)
    throw new Error(`expected success, got ${JSON.stringify(outcome)}`);
  return outcome.data as Record<string, unknown>;
}

function detail(outcome: ReplatformingWireOutcome | null): string {
  if (outcome === null || outcome.ok) throw new Error("expected a failure");
  return outcome.detail;
}

describe("demo replatforming fixtures (Go parity)", () => {
  it("serves the bounded selector inventory with an authoritative-empty scope", () => {
    const inventory = data(
      demoReplatformingResponse(
        "GET",
        "/api/v0/replatforming/selectors",
        new URLSearchParams("limit=200"),
        null,
      ),
    );
    expect(inventory.limit).toBe(200);
    expect(inventory.truncated).toBe(false);
    expect(inventory.empty_scope_count).toBe(1);
    expect(inventory.readiness).toMatchObject({ state: "ready" });
  });

  it("rejects out-of-range selector limits and offsets like the Go handler", () => {
    const route = "/api/v0/replatforming/selectors";
    expect(
      detail(demoReplatformingResponse("GET", route, new URLSearchParams("limit=201"), null)),
    ).toBe("limit must be an integer between 1 and 200");
    expect(
      detail(demoReplatformingResponse("GET", route, new URLSearchParams("limit=x"), null)),
    ).toBe("limit must be an integer between 1 and 200");
    expect(
      detail(demoReplatformingResponse("GET", route, new URLSearchParams("offset=10001"), null)),
    ).toBe("offset must be an integer between 0 and 10000");
  });

  it("pages rollups with exact totals, truncation, and next_offset", () => {
    const findings = demoReplatformingFindings(240);
    const first = data(
      replatformingWireResponse("POST", "/api/v0/replatforming/rollups", none, account, findings),
    );
    expect(first).toMatchObject({ limit: 100, next_offset: 100, offset: 0, truncated: true });
    expect(first.rollup_findings_count).toBe(100);
    const total = first.total_findings_count as number;
    expect(total).toBeGreaterThan(100);

    const last = data(
      replatformingWireResponse(
        "POST",
        "/api/v0/replatforming/rollups",
        none,
        { ...account, limit: 100, offset: 100 },
        findings,
      ),
    );
    expect(last).toMatchObject({ next_offset: null, offset: 100, truncated: false });
    expect(last.rollup_findings_count).toBe(total - 100);
  });

  it("clamps limit to 500, defaults it to 100, and floors a negative offset", () => {
    const route = "/api/v0/replatforming/ownership-packets";
    expect(
      data(demoReplatformingResponse("POST", route, none, { ...account, limit: 900 })),
    ).toMatchObject({ limit: 500 });
    expect(data(demoReplatformingResponse("POST", route, none, account))).toMatchObject({
      limit: 100,
    });
    expect(
      data(demoReplatformingResponse("POST", route, none, { ...account, offset: -5 })),
    ).toMatchObject({ offset: 0 });
  });

  it("reproduces Go's strict-decode and validation messages", () => {
    const rollups = "/api/v0/replatforming/rollups";
    const plans = "/api/v0/replatforming/plans";
    expect(
      detail(
        demoReplatformingResponse("POST", rollups, none, { ...account, scope_kind: "account" }),
      ),
    ).toBe('invalid JSON: json: unknown field "scope_kind"');
    expect(detail(demoReplatformingResponse("POST", rollups, none, { ...account, limit: 0 }))).toBe(
      "limit must be >= 1",
    );
    expect(
      detail(demoReplatformingResponse("POST", rollups, none, { ...account, limit: "5" })),
    ).toBe(
      "invalid JSON: json: cannot unmarshal string into Go struct field managementRequest.limit of type int",
    );
    expect(
      detail(
        demoReplatformingResponse("POST", plans, none, {
          ...account,
          offset: 1.5,
          scope_kind: "account",
        }),
      ),
    ).toBe(
      "invalid JSON: json: cannot unmarshal number 1.5 into Go struct field replatformingPlanRequest.offset of type int",
    );
    expect(detail(demoReplatformingResponse("POST", rollups, none, {}))).toBe(
      "scope_id or account_id is required",
    );
    expect(
      detail(demoReplatformingResponse("POST", rollups, none, { account_id: "demo-account" })),
    ).toBe("account_id must be a 12-digit AWS account ID");
    expect(
      detail(demoReplatformingResponse("POST", rollups, none, { ...account, region: "US_EAST" })),
    ).toBe("region must contain only lowercase letters, digits, and hyphens");
    expect(
      detail(
        demoReplatformingResponse("POST", rollups, none, { ...account, finding_kinds: ["bogus"] }),
      ),
    ).toBe('unsupported finding_kind "bogus"');
    expect(detail(demoReplatformingResponse("POST", plans, none, account))).toBe(
      "scope_kind is required",
    );
    expect(
      detail(demoReplatformingResponse("POST", plans, none, { ...account, scope_kind: "galaxy" })),
    ).toBe('unsupported scope_kind "galaxy"');
  });

  it("composes plan items with Go-faithful readiness parity, blast summaries, and ambiguity reasons", () => {
    const rollups = data(
      demoReplatformingResponse("POST", "/api/v0/replatforming/rollups", none, account),
    );
    const readiness = rollups.readiness_totals as {
      import_ready: number;
      needs_review: number;
      refused: number;
    };
    const plan = data(
      demoReplatformingResponse("POST", "/api/v0/replatforming/plans", none, {
        ...account,
        scope_kind: "account",
      }),
    );
    const body = plan.plan as {
      items: {
        blast_radius_group: string;
        import_candidate: { import_block?: string; refusal_reasons?: string[]; status: string };
        owner_candidates?: { ambiguity_reasons?: string[] }[];
        source_state: string;
      }[];
      non_goals: string[];
    };
    expect(body.non_goals).toHaveLength(4);
    expect(plan.ready_import_count).toBe(readiness.import_ready);
    expect(plan.refused_import_count).toBe(readiness.needs_review + readiness.refused);
    expect(
      body.items
        .filter((item) => item.import_candidate.status === "ready")
        .every((item) => Boolean(item.import_candidate.import_block)),
    ).toBe(true);
    expect(
      body.items
        .filter((item) => item.source_state === "ambiguous")
        .every(
          (item) =>
            item.import_candidate.status === "refused" &&
            item.import_candidate.refusal_reasons?.includes("review_required") &&
            (item.owner_candidates ?? []).every((cand) =>
              Boolean(cand.ambiguity_reasons && cand.ambiguity_reasons.length > 0),
            ),
        ),
    ).toBe(true);
    expect(
      body.items.every((item) =>
        ["blast-low", "blast-medium", "blast-blocked"].includes(item.blast_radius_group),
      ),
    ).toBe(true);
    expect((plan.blast_radius_summaries as unknown[]).length).toBeGreaterThan(0);
    expect((plan.wave_summaries as unknown[]).length).toBeGreaterThan(0);
  });

  it("trims whitespace around selector query ints like Go querycontract", () => {
    const inventory = data(
      demoReplatformingResponse(
        "GET",
        "/api/v0/replatforming/selectors",
        new URLSearchParams("limit= 50 &offset= 0 "),
        null,
      ),
    );
    expect(inventory.limit).toBe(50);
    expect(inventory.offset).toBe(0);
  });

  it("answers an empty authoritative scope with zero findings and no next page", () => {
    const empty = data(
      demoReplatformingResponse("POST", "/api/v0/replatforming/rollups", none, {
        scope_id: "aws:123456789012:us-west-2:s3",
      }),
    );
    expect(empty).toMatchObject({ next_offset: null, total_findings_count: 0, truncated: false });
  });
});
