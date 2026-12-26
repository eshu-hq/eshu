# Eshu Console

`apps/console` is the private read-only product console for Eshu. It is
separate from the root Cloudflare Pages homepage.

The console is role-neutral at the front door: search for a repository, service,
or workload, then open an entity workspace with story, evidence, deployment,
code, findings, and freshness context.

## Product Contract

Eshu Console turns Eshu's code-to-cloud graph into a readable operating
surface. It serves engineers, platform teams, SREs, support, directors,
executives, and finance-adjacent stakeholders who need the same graph truth at
different depths.

The console helps engineers, SREs, platform, support, and leadership answer:

- what a repository, service, or workload does, what deploys it, where it runs,
  and what depends on it
- what evidence supports each relationship, and what is known, missing,
  inferred, or stale
- whether indexing is healthy, stale, partial, or blocked, and what changed
  between retained generations
- which findings need action, which cloud resources are unmanaged or drifting,
  and which replatforming/import-plan candidates are ready or blocked
- who can reach secret metadata through reducer-owned Secrets/IAM posture facts,
  and which trust-chain gaps keep access provenance-only

Important claims lead with a plain-language summary and a clear path to the
underlying evidence.

## Design Contract

The console is a working product surface, not a homepage or generic dashboard.
Keep it bright, readable, and dense enough for repeated operational use. Use
color for relationship type, status, freshness, risk, and selection; never use
color as decoration or the only state indicator.

- Show the story and the proof together; keep non-graph summaries available when
  graph views are not the fastest path.
- Keep graph labels and table rows readable; preserve truth, freshness,
  missing-evidence, and limitation states in text.
- Avoid dark-card sameness, decorative gradients, glass effects, nested cards,
  modal-first drilldowns, and mock-data language on real-data surfaces.

## Home and its contracts

`/` is the knowledge-base front door for every employee: one box to search or
ask, a role lens (Everyone, Engineering, Security, On-call & SRE, Platform,
Support, Leadership) that only changes emphasis, plain-language "needs
attention" items, browse tiles, teams and ownership from the service catalog,
data-source coverage, and guided investigations. The previous operator
dashboard stays at `/dashboard`.

Every Home read is typed from the served OpenAPI contract, and each panel
degrades on its own (forbidden, slow, not ready) without blanking the page:

1. `go/internal/query/openapi/console_home_contracts_test.go` pins
   `src/api/contracts/homeContracts.json` (the Home routes' 200 schemas) to the
   served spec. After a contract change, regenerate it:
   `cd go && go test ./internal/query/openapi -run TestConsoleHomeContractsSnapshotIsCurrent -update`
2. `node scripts/console-contract-types.mjs` regenerates the wire types in
   `src/api/contracts/wire/` from that snapshot.
3. `src/api/contracts/homeContracts.test.ts` fails if the wire types are stale
   or if any demo Home fixture (`src/api/demoHomeFixtures.ts`) is not a valid
   instance of its contract, so demo mode renders exactly what a live API
   returns.

The console defaults to a light theme; the top-bar toggle switches to dark and
the choice is remembered per browser.

## Modes

### Demo mode

Demo mode uses typed fixtures only. It is explicit, not the local default. Use
it for public demos, screenshots, and development when no Eshu API is running.

Demo mode must not imply that public users can browse real Eshu data.

### Private real-data mode

Private mode points the console at an Eshu API base URL, such as a local Compose
stack or an internal deployment.

The local development default is `/eshu-api/`, which the console Vite server
proxies to `http://127.0.0.1:8080`. Start a local Eshu API before opening the
console if you want real data. The proxy target is overridable with the
`ESHU_DEV_PROXY_TARGET` environment variable (for example, to point at a stack
bound to a non-default host port without editing `vite.config.ts`).

Real-data deployments are protected by Eshu's shipped authentication and
authorization controls: local sessions, OIDC/SAML/GitHub SSO, TOTP MFA,
role-based access control (RBAC) with repository/scope grants, and governance
audit logs. The console remains read-only for graph and infrastructure data
(admin identity and policy routes are RBAC-gated and audit-logged). Keep private
deployments behind TLS and appropriate network controls because indexed
repositories, infrastructure, runtime state, and security findings remain
sensitive.

## Local Development

From the repository root:

```bash
npm run console:test
npm run console:i18n:check
npm run console:typecheck
npm run console:build
npm run console:bundle-report
```

`console:typecheck` builds two projects over `src`. `tsconfig.app.json` checks
shipped code with no Node, Vitest, or jest-dom globals, so `process.env` or
`Buffer` in shipped code fails it. It excludes `src/test/`, `*.test.ts(x)`,
`*.testSupport.ts(x)`, `*TestSupport.ts(x)`, and `*TestFixtures.ts(x)`.
`tsconfig.test.json` checks all of `src` with those test and Node types. Name
any new test-only helper to match one of those patterns.
`console:build` runs the Vite build and then enforces the documented bundle
budget against the emitted chunks.
`console:i18n:check` validates that shell message references resolve against the
default English catalog.
`console:bundle-report` prints the post-build bundle composition table used in
CI logs; `first-load?` marks the main entry and eager vendor chunks as `yes` and
route/diagram async chunks as `no`.

Run the console dev server:

```bash
npm run --prefix apps/console dev
```

The root helper scripts run against the console Vite config while sharing the
repository lockfile and dependency install.

## Feature Map And Verification CLI

[`specs/console-feature-map.v1.yaml`](../../specs/console-feature-map.v1.yaml)
lists every route in `src/appRoutePaths.ts`: feature id, entry path, primary
interactions, DOM and request checks, and capture target. Add or remove the
entry in the same change as the route; `console:test` fails when they disagree.
Run these from the repository root after `npx playwright install chromium`:

```bash
npm run console:verify -- list    # feature ids and entry paths
npm run console:verify -- open admin click 'role=tab[name="Sign-in policy"]' \
  snapshot screenshot e2e-artifacts/console-verify/admin.png check-invariants
npm run console:verify -- session # one command per stdin line, one browser
npm run console:verify -- explore --seed 7 --steps 400 [--feature admin]
npm run console:verify:test       # real-browser harness, a blocking CI step
```

| Command | Effect |
| --- | --- |
| `open <feature>` | Load the entry path and check the map's selectors and requests. |
| `click <selector>`, `fill <selector> <value>`, `select <selector> <value>` | Drive the first match of a Playwright selector. |
| `snapshot` | Print the accessibility snapshot of the capture target. |
| `screenshot <path>` | Save a `.png` or `.jpg` of the capture target. |
| `check-invariants` | Fail on any console error, uncaught page error, or HTTP 5xx seen since the run started. |

Commands on one line share a browser; each run starts its own. A failed step
exits 1, a usage error exits 2. `session` reports a malformed line, runs none of
it, reads on, and exits 2 at end of input even if a step also failed.

`explore` opens every feature and runs its interactions, then makes `--steps`
seeded random moves (open, interaction, back, forward), checking after each. An
interaction move uses the feature whose route the page is on, so it follows
clicks and history; off every explored route it reopens the last feature first.
A random move is skipped when its target is missing or covered by a drawer.
`explore` also runs daily in `console-explore.yml`; a failure prints the seed
that replays it.

The CLI drives only the mocked API (`e2e/mockApi.ts`). It has no real-API option
and records no trace, so screenshots and snapshots hold fixture data, not bearer
tokens. A clean run is not proof of live-data behavior; use the live gate below.

## Live E2E Gate

`npm run console:e2e` drives the PRIVATE/LIVE console against a local Docker
Compose stack and proves every major route renders real data or an explicit
empty/unavailable state with **no demo fallback, no unhandled browser console
errors, and no unexpected failed network requests**. Pass/fail logic lives in
the unit-tested pure module `src/e2e/routeAssertions.ts`; the Playwright runner
`e2e/runConsoleLiveE2E.ts` (bootstrapped via Vite SSR in
`scripts/console-live-e2e-runtime.mjs` and type-checked by
`npm run console:typecheck` / `console:e2e:typecheck`) captures browser signals
and feeds that evaluator.

The gate seeds `localStorage` with `{ mode: "private", apiBaseUrl: "/eshu-api/" }`,
starts the Vite dev server (`/eshu-api` proxy), retrieves the one-time initial
credential, claims a fresh identity through the setup wizard against an isolated
auth schema (leaving retained facts, graph, and public identity rows untouched),
and runs every catalogued route with the resulting HttpOnly session cookie.
Authoritative comparator reads use the same browser session. Durable artifacts
(per-route screenshots, JSON report with redacted URL shapes and cold/navigation
timing diagnostics) are written under gitignored
`e2e-artifacts/console-live-e2e/<ESHU_E2E_PROOF_ID>/` — never headers, query
values, cookies, or credentials.

Key route contracts exercised:

- **Code Graph**: uses the authenticated repository catalog plus a bounded
  `POST /api/v0/code/structure/inventory` page (capped at 100 entities with
  explicit truncation); dead-code findings stay a derived overlay. Deep links
  canonicalize to `/code-graph?repo_id=<canonical-id>&entity_id=<optional-anchor>`,
  relationship stories supply six typed edge families with provenance, and
  import-cycle reads stay repository-scoped with no untyped duplicate request.
- **Semantic Search**: uses the authenticated repository catalog, stores the
  canonical ID in URL/requests while showing the human label, and refuses
  ambiguous or unavailable legacy links instead of running an unscoped search.
- **Vulnerabilities ("Reachable in services" → "By service")**: queries
  `GET /api/v0/supply-chain/impact/inventory` on open (`profile=precise` default,
  `comprehensive` via toggle; mismatched profile echo is an error). Unattributed
  groups render as "No service attributed" (non-link, never complete); group
  counts disclose multi-service overlap and link to filtered finding lists.

Playwright trace capture is default-off because traces can retain bearer
headers. Opt in locally with `ESHU_CONSOLE_E2E_TRACE=1 npm run console:e2e`, and
delete `e2e-artifacts/console-live-e2e/<ESHU_E2E_PROOF_ID>/trace.zip` right
after use.

### Exact local command sequence

```bash
# 1. Keep the retained Compose project running, then install browser dependencies.
npm ci
npx playwright install chromium

# 2. Run the retained-corpus lifecycle helper (isolated auth schema + API sidecar
#    on retained Postgres/graph stores; set ESHU_KEEP_RETAINED_PROOF=true to keep).
ESHU_E2E_RETAINED_PROJECT=eshu \
ESHU_E2E_COMPOSE_ENV_FILE=e2e-artifacts/.env.console-e2e \
ESHU_E2E_RETAINED_API_PORT=18086 \
ESHU_E2E_CONSOLE_PORT=5182 \
ESHU_E2E_WIZARD_NEW_PASSWORD="$LOCAL_PROOF_PASSWORD" \
ESHU_E2E_CORPUS_ATTESTATION="$CORPUS_ATTESTATION" \
ESHU_E2E_CORPUS_REPOSITORY_COUNT="$CORPUS_REPOSITORY_COUNT" \
ESHU_E2E_INCIDENT_ID="$INCIDENT_ID" \
ESHU_E2E_SERVICE_NAME="$SERVICE_NAME" \
ESHU_E2E_SECRETS_SCOPE_ID="$SECRETS_SCOPE_ID" \
ESHU_E2E_CLOUD_SCOPE_ID="$CLOUD_SCOPE_ID" \
ESHU_E2E_AWS_SCOPE_ID="$AWS_SCOPE_ID" \
ESHU_E2E_SEMANTIC_REPOSITORY_ID="$SEMANTIC_REPOSITORY_ID" \
ESHU_E2E_SEMANTIC_QUERY="$SEMANTIC_QUERY" \
scripts/run-console-retained-e2e.sh
```

Use a distinct `ESHU_E2E_RETAINED_PROOF_ID`, API port, and
`ESHU_E2E_CONSOLE_PORT` (default `5180`) for concurrent runs; cleanup only
removes its own sidecar and proof schema. Export browser-runner inputs and
`ESHU_E2E_API_BASE` explicitly (never `source` Compose env files). Optional
diagnostic flags: `ESHU_E2E_ROUTE_PATHS` (comma-separated exact eligible paths;
filtered runs do not replace the full gate) and `ESHU_E2E_AUTH_MODE=bearer` with
`ESHU_E2E_API_KEY` (excludes Profile/Admin; does not satisfy the browser-session
acceptance gate). Never commit anything under `e2e-artifacts/`.

Every durable report records a non-secret proof manifest (`ESHU_E2E_PROOF_ID`,
`ESHU_E2E_SOURCE_HASH`, `ESHU_E2E_RUNNER_HASH`, `ESHU_E2E_API_IMAGE_DIGEST`,
`ESHU_E2E_API_VERSION`, `ESHU_E2E_NORNIC_IMAGE_DIGEST`, `ESHU_E2E_NORNIC_VERSION`,
`ESHU_E2E_NODE_VERSION`, `ESHU_E2E_PLAYWRIGHT_VERSION`, launched browser version,
`ESHU_E2E_CORPUS_ATTESTATION` / deprecated `ESHU_E2E_CORPUS_IDENTITY`, and
`ESHU_E2E_CORPUS_REPOSITORY_COUNT` validated against live inventory). Retained
runs also require real local anchors (`ESHU_E2E_INCIDENT_ID`,
`ESHU_E2E_SERVICE_NAME`, `ESHU_E2E_SECRETS_SCOPE_ID`, `ESHU_E2E_CLOUD_SCOPE_ID`,
`ESHU_E2E_AWS_SCOPE_ID`, `ESHU_E2E_SEMANTIC_REPOSITORY_ID`,
`ESHU_E2E_SEMANTIC_QUERY`) and fail closed if an anchor, real advisory result,
or authoritative route shape is missing.

## Browser-Auth E2E Gate

`npm run console:e2e:auth` (`scripts/run-auth-e2e.sh`, `e2e/runAuthE2E.ts`)
proves the first-run auth flow on a fresh `docker-compose.e2e.yaml` stack
(project `eshu-e2e-auth`, torn down with `down -v` unless
`ESHU_KEEP_COMPOSE_STACK=true`): first-run wizard, one-time credential claim,
OIDC provider add/test/enable, non-admin SSO login with `/admin` 403 gating,
`require_sso` guardrail enforcement (rejecting premature enable with 400 and
supporting local break-glass), MFA, and negative-secret-leakage scanning
(`e2e/authE2ELeakage.ts`).

```bash
npm run console:e2e:auth
```

## API Contract

The console treats `application/eshu.envelope+json` as the canonical response
contract. Screen code must preserve:

- `truth.level`
- `truth.profile`
- `truth.freshness.state`
- structured `error.code`
- limits, truncation, and unsupported-capability states when an API returns
  them
- Secrets/IAM posture routes as reducer read models even while graph projection
  remains gated/default-off

Do not flatten truth and freshness into generic loading or error states.

### Dead Code count and filter contract

The Dead Code route treats `POST /api/v0/code/dead-code` as a bounded candidate
window, not a corpus-wide aggregate. Its candidate, repository, estimated-LOC,
kind, and confidence counts describe only the rows returned by the current
response. The repository breakdown is an on-demand view of that same window;
it must not be labeled as a complete affected-repository inventory when the
response is truncated.

Keep `display_truncated` and `candidate_scan_truncated` visible as separate
conditions. The first means the filtered display was clipped at the requested
limit; the second means the bounded raw candidate scan stopped before exhausting
the selected labels. The combined legacy `truncated` field does not erase that
distinction.

Repository choices reuse the authenticated session-owned repository catalog and
show both a friendly name and canonical identifier. Language choices combine
the response's advertised `analysis.dead_code_language_maturity` keys with
languages observed in the returned rows. Selecting a supported candidate kind
must issue the exact server-side `candidate_kind`; resetting to all kinds must
remove it.

Only private/live mode owns the bounded Dead Code POST and its repository and
language selectors. Demo mode renders its model fixtures without issuing that
live request or exposing server-only selectors.

Keep the Dead Code route shell eager so navigation can render useful content
without waiting for a route-level module hop. The repository coverage tile,
hidden breakdown implementation, and candidate-row renderer may remain small
lazy chunks; mount the hidden breakdown boundary during the initial render so
opening it is synchronous after the route becomes interactive. This boundary
keeps the main console bundle within its enforced budget without moving the
whole route behind a loading screen.

Cloud drift surfaces use bounded POST readbacks:

- `POST /api/v0/cloud/runtime-drift/findings`
- `POST /api/v0/aws/runtime-drift/findings`
- `POST /api/v0/iac/unmanaged-resources`
- `POST /api/v0/iac/management-status/explain`
- `POST /api/v0/iac/terraform-import-plan/candidates`

The console must render safety gates, missing evidence, pagination, and refused
candidate state as read-only context. It must not emit Terraform HCL, run
Terraform, import resources, or mutate cloud state.

The Changed Since console surface is backed by:

- `GET /api/v0/freshness/changed-since`
- `GET /api/v0/freshness/services/changed-since`
- `GET /api/v0/freshness/generations`

It must keep retained-window limits visible. When the API returns
`unavailable=true` or `unavailable_reason=retention_expired`, the page must show
that unavailable state instead of treating the result as an empty diff.
Repository mode uses the caller-authorized repository catalog as a searchable
canonical selector. Selecting a new repository immediately clears prior-scope
evidence, drops obsolete scope/baseline URL state, and performs one bounded
generation lookup before loading the new comparison. File samples show a human
path first while retaining the raw stable fact key as diagnostic detail.

## IaC Inventory

The `/iac` page is a bounded view of `GET /api/v0/iac/resources`, not a
client-side snapshot of the full corpus. In live mode, the URL owns the applied
query and kind/type/provider/module/repository filters. Every filter change,
browser-history transition, or keyset page request cancels the superseded HTTP
read; late responses cannot replace the newer view.

When requested, the API supplies authoritative current totals and bounded
selector facets across the caller-authorized inventory. Each row links its
canonical repository id and source location to
`/repositories/:repoId/source?path=...&lineStart=...`. Demo mode continues to
filter fixture rows locally and never calls the live API.

No-Observability-Change: the page uses the existing API envelope truth,
freshness, loading, empty, and error states. Request cancellation changes no
telemetry or wire contract.

## Service Evidence Graph

The Service Story page (`/service-story`, `/service-story/:serviceName`) renders
the bounded `service_story` visualization packet as an interactive code-to-cloud
graph. It is purely source-backed:

- It fetches `GET /api/v0/services/{service_name}/story`, then derives the packet
  with `POST /api/v0/visualizations/derive` (`view: "service_story"`). The derive
  route is a side-effect-free transformation, so the console performs no
  client-side graph synthesis.
- Packet roles keep the workload as the sole service anchor and place source,
  deployment configuration, proven runtime, and downstream nodes in separate lanes.
- Repository observations reconcile only through a privacy-safe canonical key,
  never by label. The panel retains every proven role, hashed scope, and evidence handle.
- Relationship rows lead with human labels, roles, and readable verbs. Opaque
  `viznode:*` endpoints remain secondary diagnostics.
- Truncation stays visible with known drop counts or a count-free bounded-subset
  message when the source does not expose exact counts.
- Empty, unsupported, partial, and error states are first-class UI. The page
  never renders a stale graph when the story or derive route fails.
- Selecting a node or an evidence-lane relationship pill opens the shared inline
  **evidence panel** (`EvidencePanel`, see below) that shows the truth label,
  packet truth basis/level/freshness, joined facts, the source evidence handle
  (with a link into repository source when present), and limitations. Missing
  optional fields render an explicit "not provided" state and unknown truth
  labels render literally, so the panel never hides uncertainty or collapses on
  partial data. It is keyboard-closable (Escape) and focuses its close control on
  open.

### Workbench tabs

`/service-story/:serviceName` is a three-tab workbench with no `useEffect` in the
page or its tabs. Each tab loads through `useAsyncResource` with an `AbortSignal`
and `resetDataOnReload`. The service name lives in the route path; `tab`, `list`,
`lane`, `section`, `offset`, and `limit` live in the query string, and the default
tab is omitted so URLs stay clean. A tab mounts only when active, so inactive tabs
send no requests.

| Tab | Requests | What it shows |
| --- | --- | --- |
| Story & Evidence Graph (default) | `GET /services/{name}/story`, `POST /visualizations/derive` | The graph, relationship rows, and inline evidence panel described above. |
| Derived Lanes | the same story and derive pair | The derive packet's nodes (filterable by lane) or edges as a table. |
| Context & Instances | `GET /services/{name}/context` | Instances, entrypoints, hostnames, network paths, dependents, and consumer repositories. |

Paging is client-side. The story and context routes accept no `limit`, `cursor`,
or `offset`. Go cuts each context list at 50 rows (`ContextStoryItemLimit`) and
reports the pre-cut totals on `result_limits`; the derive packet is capped at 60
nodes and 120 edges. The tabs page 10, 25 (default), or 50 rows over what the
server already returned, show "server cap 50 rows per list" with the pre-cut
total when a list was cut, and never send paging parameters. The offset stays in
the URL, so Retry after a failed load resumes on the same page, and a failed
reload clears prior rows instead of leaving them under an error alert.

Demo mode and the Playwright route doubles serve the same synthetic fixtures
(`src/api/demoServiceStoryFixtures.ts`).

See `docs/public/reference/answer-packets.md#visualization-packets` for the packet contract.

## Evidence Panel Primitive

`EvidencePanel` (`src/components/EvidencePanel.tsx`) is the reusable, inline
evidence-panel primitive behind the console-wide "everything clickable reveals
its evidence" pattern. Any clickable element — a graph node or edge, a service
story evidence-lane pill, a stat tile, or a table row — maps its facts into the
packet-agnostic `EvidencePanelData` contract and renders the panel in-flow next
to the element, with no modal scrim, so the operator keeps page context.

The contract is intentionally decoupled from any single API shape so the same
primitive backs many surfaces:

- `title` / `kindLabel` — the element identity and what was selected.
- `truthLabel` — the per-element truth signal. Known labels (`exact`, `derived`,
  `fallback`) render as a colored Truth chip; unknown labels render literally so
  uncertainty is never normalized away. `fallback` maps to the console
  `inferred` vocabulary.
- `truth` — the envelope-level basis/level/freshness, or `null` when the source
  returned none (rendered as an explicit unavailable state).
- `facts` / `sections` — joined label/value rows; empty values are dropped rather
  than rendered as blank rows.
- `evidence` / `limitations` — supporting evidence and bounded-subset caveats.
- `sourceHref` / `sourceLabel` — an optional deep link into indexed source.

Per-surface mappers keep pages thin and testable:
`visualizationEvidencePanelData` maps a `VisualizationPacket` node/edge selection
(Service Story), and `graphNodeEvidencePanelData` / `graphEdgeEvidencePanelData`
map `GraphModel` nodes/edges (Graph Explorer). New adopters add a small mapper to
this contract rather than coupling the panel to their data shape. Each evidence
fetch is bounded and source-backed, so opening a panel stays within the
few-seconds interaction budget.

## Service Intelligence Report

The Service Report page (`/service-report`, `/service-report/:serviceName`)
renders the service investigation packet from
`GET /api/v0/investigations/services/{service_name}` in report mode: coverage
state (complete/partial/unknown), evidence families, findings, repository scope,
and suggested investigations.

- Complete, partial, unsupported, empty, stale, and API-failure states are all
  preserved as visible UI; the page never shows stale report content on error.
- Suggested investigations are clickable **only** when the backing tool maps to a
  console destination with valid inputs (e.g. `get_service_story` → the evidence
  graph for the same service). Tools with no console destination render as plain
  text so the operator still sees the recommendation without a dead link.
- The page links into the evidence graph view for the same service.

## Ask Eshu

The Ask Eshu page (`/ask`) is the natural-language Q&A surface over the
code-to-cloud graph. It fronts `POST /api/v0/ask`: the user asks in plain
language, the backend runs the bounded agent loop, and the page renders an
evidence-backed answer — prose, a Mermaid diagram, or an exported artifact
(JSON/YAML/CSV/Markdown).

- The client (`src/api/askEshu.ts`) defaults to the SSE variant
  (`Accept: text/event-stream`) so `trace` steps stream into a live reasoning
  timeline; it falls back to the synchronous JSON path and supports cancel via an
  `AbortController`. Normalization lives in `src/api/askEshuNormalize.ts`.
- Components live in `src/components/ask/`: `AskInput`, `ReasoningTrace`,
  `AnswerView`, `ArtifactCard`, `TruthBadge`, `EvidenceList`, and the
  empty/error states. Mermaid is **lazy-loaded** (dynamic `import`) and rendered
  with `securityLevel: "strict"`, falling back to the diagram source on failure.
- Every answer **leads with the truth-class label and evidence**, not just
  prose. When narration is off the answer is evidence-only (`answer_prose` is
  empty); the page presents the trace, artifacts, and limitations and never shows
  partial results as complete.
- States are first-class: streaming, success, partial, evidence-only, disabled
  (503 / narration disabled), bad request (400), network abort, and demo mode
  (no live engine). The capability probe is
  `GET /api/v0/status/answer-narration`.
- Ask accepts both the **shared/admin** token and **scoped tokens**. A scoped
  caller's answer is bounded to its grant: the engine's in-process runner
  re-dispatches every inner tool call through the same scoped-route gate, so the
  model can only reach routes that are themselves scope-safe. A tool mapped to a
  non-allowlisted route returns 403 to the runner and surfaces as an unsupported
  tool in the answer — never as cross-scope data. Unauthenticated requests
  (no valid token) receive 401. No customer or workspace identity is baked into
  the example prompts.

## Related Docs

- `docs/public/reference/http-api.md`
- `docs/public/reference/truth-label-protocol.md`
- `docs/public/reference/answer-packets.md#visualization-packets`
- `docs/public/use/trace-infrastructure.md#visualization-and-bundles`
