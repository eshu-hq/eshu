// authMcpE2EGraphSeed.ts — graph + compose-log helpers for the MCP-identity
// E2E suite's negative-leakage module (F-9, issue #5170, design §5).
//
// Why a graph seed at all: list_indexed_repositories (GET /api/v0/repositories)
// is GRAPH-backed in this stack — RepositoryHandler.Neo4j is wired
// (the API wiring does so; the removed MCP entrypoint did the same,
// eshu-hq/eshu#9670), so the handler runs
// `MATCH (r:Repository) ...` against the graph, NOT the Postgres content store.
// A psql seed therefore cannot populate it (the design's "psql cross-tenant
// seed" wording predates that finding — see runAuthMcpE2E.ts's seed-step
// comment for the full adaptation). On a zero-corpus stack there is nothing
// to row-filter, so the scoped-vs-AllScopes visibility assertion would pass
// vacuously; this seeds exactly one Repository node so the assertion is real.
//
// The seed is additive and the whole stack is torn down after every run
// (scripts/run-auth-mcp-e2e.sh's `down -v`), so it never contaminates a later
// run — matching the psql-seed precedent (authE2ELocalMemberFlow.ts).
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { authE2EComposeArgs } from "./authE2EComposeArgs";

const execFileAsync = promisify(execFile);

// SEEDED_REPOSITORY_ID is the id of the single Repository node the suite
// seeds. AllScopes credentials must see it; a scoped (grant-empty) credential
// must not (design §5's non-vacuous row-filter proof).
export const SEEDED_REPOSITORY_ID = "e2e-seed-repo-default";

// SEED_GRAPH_REPOSITORY_CYPHER stamps evidence_source: 'projector/canonical' so
// the seeded Repository node stays visible under default include_stubs=false.
export const SEED_GRAPH_REPOSITORY_CYPHER =
  "CREATE (r:Repository {id: $id, name: $id, evidence_source: 'projector/canonical'}) RETURN r.id AS id";

// seedGraphRepository CREATEs one Repository node in the stack's Neo4j graph
// through `docker compose exec neo4j cypher-shell`, the same way the suite
// seeds Postgres with `exec postgres psql` (authMcpE2EPsql.ts). The neo4j
// service publishes no host ports (docker-compose.e2e.yaml), so the seed needs
// no port wiring and cannot hit another stack's graph. Uses a plain
// single-label CREATE with the id passed as a parameter and stamps
// evidence_source: 'projector/canonical' so the default include_stubs=false
// RepositoryHandler path reads it back with `MATCH (r:Repository)`.
// neo4j/change-me is the compose default (docker-compose.neo4j.yml NEO4J_AUTH).
export async function seedGraphRepository(
  repoRoot: string,
  project: string,
  repoId: string,
): Promise<void> {
  const params = `{id: ${JSON.stringify(repoId)}}`;
  const { stdout } = await execFileAsync(
    "docker",
    [
      ...authE2EComposeArgs(project),
      "exec",
      "-T",
      "neo4j",
      "cypher-shell",
      "-u",
      "neo4j",
      "-p",
      process.env.ESHU_NEO4J_PASSWORD ?? "change-me",
      "--format",
      "plain",
      "-P",
      params,
      SEED_GRAPH_REPOSITORY_CYPHER,
    ],
    { cwd: repoRoot, maxBuffer: 1024 * 1024 },
  );
  // Plain format prints the column header, then the quoted value.
  if (!stdout.includes(JSON.stringify(repoId))) {
    throw new Error(`seedGraphRepository: CREATE did not return ${repoId}: ${stdout}`);
  }
}

// collectComposeServiceLogs returns one compose service's full stdout+stderr,
// the generic sibling of authE2ELeakage.ts's eshu-only collectApiContainerLogs
// (that helper hardcodes the "eshu" service; the leakage matrix needs
// mcp-server and mock-github too). Reads the whole log with a generous buffer
// so a non-empty read can be asserted by the caller.
export async function collectComposeServiceLogs(
  repoRoot: string,
  project: string,
  service: string,
): Promise<string> {
  const { stdout, stderr } = await execFileAsync(
    "docker",
    [...authE2EComposeArgs(project), "logs", "--no-color", service],
    { cwd: repoRoot, maxBuffer: 128 * 1024 * 1024 },
  );
  return `${stdout}\n${stderr}`;
}

// parseOidcBearerDenialOutcomes extracts the distinct set of `outcome` values
// from the mcp-server JSON log's "oidc bearer token denied" lines
// The satellite edge verifier emits the message plus iss + outcome
// (mirroring core's deny()), never the raw token. Plain slog carries the message
// as "msg" while core's unified telemetry logger renames it to "message"
// (go/internal/telemetry/logging.go's unifiedReplaceAttr), so both keys are
// accepted. This is the observable the distinct-denial matrix asserts on,
// because denial-side governance_audit reason_codes do not exist on the
// satellite path (tracked follow-up: eshu-hq/eshu#5567).
export function parseOidcBearerDenialOutcomes(logs: string): Set<string> {
  const outcomes = new Set<string>();
  for (const line of logs.split("\n")) {
    const trimmed = line.trim();
    if (!trimmed.includes("oidc bearer token denied")) {
      continue;
    }
    // The compose log prefixes each line with "<service>  | "; find the JSON.
    const braceIdx = trimmed.indexOf("{");
    if (braceIdx === -1) {
      continue;
    }
    try {
      const parsed = JSON.parse(trimmed.slice(braceIdx)) as {
        message?: string;
        msg?: string;
        outcome?: string;
      };
      const msg = parsed.message ?? parsed.msg;
      if (msg === "oidc bearer token denied" && typeof parsed.outcome === "string") {
        outcomes.add(parsed.outcome);
      }
    } catch {
      // Not a JSON denial line (e.g. a wrapped/continuation line); skip.
    }
  }
  return outcomes;
}
