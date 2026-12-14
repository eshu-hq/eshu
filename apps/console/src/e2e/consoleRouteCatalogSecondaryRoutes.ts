import { securityConsoleRoutes } from "./consoleRouteCatalogSecurityRoutes";
import { type ConsoleRoute, liveState } from "./consoleRouteCatalogTypes";
import {
  bootstrapOwnership,
  getResponse,
  postResponse,
  routeOwnership,
} from "./consoleRouteResponseOwnership";

// The /replatforming workbench (#12820) mounts only its active tab, so the
// retained submit and pagination steps prove the default Rollups tab request
// alone; the lazy Plans and Ownership tabs issue nothing until selected.
const replatformingResponses = [postResponse("/api/v0/replatforming/rollups")] as const;

export const secondaryConsoleRoutes: readonly ConsoleRoute[] = [
  {
    path: "/operations",
    label: "Operations",
    area: "operations",
    workflow: {
      id: "operations-live-stages",
      kind: "state",
      anySelectors: [".ops-stage-tiles"],
      requiredResponses: [getResponse("/api/v0/status/operations")],
      forbiddenText: "Live operations board is unavailable from this source.",
    },
  },
  {
    path: "/collector-readiness",
    label: "Collector Readiness",
    area: "operations",
    workflow: liveState(
      "collector-readiness-live-table",
      [".collector-readiness-table tbody tr"],
      [],
      [
        {
          selector: ".collector-readiness-page .empty",
          exactText: "No collector readiness rows from this source.",
        },
      ],
      bootstrapOwnership(getResponse("/api/v0/status/collector-readiness")),
    ),
  },
  {
    path: "/capabilities",
    label: "Capabilities",
    area: "operations",
    workflow: liveState(
      "capabilities-live-matrix",
      [".table-scroll .tbl.wide tbody .t-name"],
      ["Capability matrix unavailable from this source."],
      [
        {
          selector: ".table-scroll .tbl.wide tbody td.empty",
          exactText: "No capabilities from this source.",
        },
      ],
      routeOwnership(getResponse("/api/v0/capabilities")),
    ),
  },
  {
    path: "/surface-inventory",
    label: "Surface Inventory",
    area: "operations",
    workflow: {
      id: "surface-inventory-filter",
      kind: "fill",
      selector: 'input[placeholder="Filter surfaces…"]',
      value: "reducer",
      outcomeSelector: "table tbody",
      requireOutcomeChange: true,
      requiredResponses: [getResponse("/api/v0/surface-inventory", { limit: "1000" })],
      forbiddenText: "Surface inventory is unavailable from this source.",
    },
  },
  // /security through /dependencies, in catalog order.
  ...securityConsoleRoutes,
  {
    path: "/dead-code",
    label: "Dead Code",
    area: "graph",
    workflow: {
      id: "dead-code-exact-kind-filter",
      kind: "exactKind",
      groupSelector: '[aria-label="Dead-code kind filter"]',
      preferredName: "Trait",
      outcomeCellSelector: ".evidence-workbench tbody tr.cloud-row td:nth-child(2)",
      expectedRequestPath: "/api/v0/code/dead-code",
      expectedRequestMethod: "POST",
      acceptedResponseStatuses: [200],
      deadCodeControls: {
        applyName: "Apply",
        breakdownLinkSelector: '#dead-code-repository-breakdown a[href^="/dead-code?repo_id="]',
        breakdownSelector: '#dead-code-repository-breakdown[aria-label="Repository breakdown"]',
        breakdownToggleName: "Show repository breakdown",
        countScopeSelector: ".dead-code-scan-status",
        expectedCountScopeText: "returned result window, not the corpus",
        languageOptionsSelector: "#dead-code-language-options option",
        languageSelector: 'input[aria-label="Language selector"]',
        observedLanguageSelector: ".evidence-workbench .dead-code-row-language",
        repositoryOptionsSelector: "#dead-code-repository-options option",
        repositorySelector: 'input[aria-label="Repository selector"]',
        resetKindName: "All kinds",
      },
      forbiddenText: "Failed to load:",
    },
  },
  {
    path: "/relationships",
    label: "Relationships",
    area: "graph",
    workflow: {
      id: "relationships-live-verbs",
      kind: "state",
      anySelectors: [".rel-verb-row"],
      requiredResponses: [
        {
          path: "/api/v0/relationships/catalog",
          method: "POST",
          acceptedStatuses: [200],
        },
      ],
      forbiddenText: "Relationships unavailable:",
    },
  },
  {
    path: "/nodes",
    label: "Nodes",
    area: "graph",
    workflow: {
      id: "nodes-filter",
      kind: "fill",
      selector: 'input[aria-label="Find a node by name, type or account"]',
      value: "repository",
      requestKey: "q",
      outcomeSelector: ".panel-body",
      expectedRequestPath: "/api/v0/graph/entities",
      expectedRequestMethod: "GET",
      acceptedResponseStatuses: [200],
      forbiddenText: "Graph entity inventory unavailable from this source.",
    },
  },
  {
    path: "/impact",
    label: "Impact",
    area: "graph",
    workflow: liveState(
      "impact-live-evidence",
      [".impact-truth"],
      [],
      [],
      routeOwnership(
        postResponse("/api/v0/impact/change-surface/investigate"),
        postResponse("/api/v0/impact/trace-deployment-chain"),
      ),
    ),
  },
  {
    path: "/changed-since",
    label: "Changed Since",
    area: "graph",
    workflow: liveState(
      "changed-since-live-evidence",
      [".changed-since-summary"],
      ["Changed-since data unavailable", "No changed-since data loaded."],
      [],
      routeOwnership(
        getResponse("/api/v0/freshness/generations"),
        getResponse("/api/v0/freshness/changed-since"),
      ),
    ),
  },
  {
    path: "/replatforming",
    label: "Replatforming",
    area: "service",
    workflow: {
      id: "replatforming-retained-scope",
      kind: "submit",
      fields: [
        {
          requestKey: "account_id",
          selector: 'input[aria-label="Account"]',
          valueFromSelector: "#replatforming-accounts option",
        },
        {
          requestKey: "region",
          selector: 'input[aria-label="Region"]',
          valueFromSelector: "#replatforming-regions option",
        },
      ],
      role: "button",
      name: "Review plan",
      scopeSelector: ".replatforming-query",
      expectedRequestPath: "/api/v0/replatforming/rollups",
      expectedRequestMethod: "POST",
      acceptedResponseStatuses: [200],
      outcomeSelector: ".replatforming-truth",
      additionalOutcomeSelectors: [
        '[data-testid="replatforming-rollups-tab"] .replatforming-section',
        '[data-testid="replatforming-page-window"]',
      ],
      pagination: {
        nextName: "Next page",
        previousName: "Previous page",
        offsetQueryKey: "offset",
        expectedRequests: replatformingResponses,
      },
      forbiddenSelectors: [".replatforming-page .src-err"],
    },
  },
  {
    path: "/ci-cd/run-correlations",
    label: "CI/CD Run Correlations",
    area: "operations",
    workflow: liveState(
      "ci-cd-live-correlations",
      [".cicd-truth"],
      [],
      [],
      routeOwnership(
        getResponse("/api/v0/ci-cd/run-correlations/count"),
        getResponse("/api/v0/ci-cd/run-correlations/inventory"),
      ),
    ),
  },
  {
    path: "/ask",
    label: "Ask Eshu",
    area: "ask",
    workflow: {
      id: "ask-live-exact-indexed-repository-count",
      kind: "askExactCount",
      prompt:
        "How many repositories are currently indexed? Return the count and cite the evidence used.",
      fieldSelector: 'textarea[aria-label="Ask Eshu a question"]',
      role: "button",
      name: "Ask Eshu",
      expectedRequestPath: "/api/v0/ask",
      acceptedResponseStatuses: [200],
      outcomeSelector: ".answer-panel",
      resultRef: "eshu://api-result/repositories",
    },
  },
  {
    path: "/content-search",
    label: "File content search",
    area: "repositories",
    workflow: {
      id: "file-content-search-live-result",
      kind: "submit",
      fields: [
        {
          requestKey: "query",
          selector: 'input[aria-label="Content pattern"]',
          valueEnv: "ESHU_E2E_SEMANTIC_QUERY",
        },
      ],
      role: "button",
      name: "Fresh search",
      scopeSelector: ".content-search-page form",
      expectedRequestPath: "/api/v0/content/files/search",
      expectedRequestMethod: "POST",
      acceptedResponseStatuses: [200],
      outcomeSelector: '.content-search-page [aria-label="File content results"]',
      forbiddenSelectors: ['[role="alert"]'],
    },
  },
  {
    path: "/semantic-search",
    label: "Semantic Search",
    area: "ask",
    workflow: {
      id: "semantic-search-live-result",
      kind: "submit",
      fields: [
        {
          interaction: "select",
          requestKey: "repo_id",
          selector: 'select[aria-label="Repository"]',
          valueEnv: "ESHU_E2E_SEMANTIC_REPOSITORY_ID",
        },
        {
          requestKey: "query",
          selector: 'input[aria-label="Search query"]',
          valueEnv: "ESHU_E2E_SEMANTIC_QUERY",
        },
      ],
      role: "button",
      name: "Search",
      scopeSelector: ".semantic-search-form",
      expectedRequestPath: "/api/v0/search/semantic",
      expectedRequestMethod: "POST",
      acceptedResponseStatuses: [200],
      outcomeSelector: ".sem-result-row",
      forbiddenSelectors: [".src-err"],
    },
  },
  {
    path: "/guided-questions",
    label: "Guided Questions",
    area: "ask",
    workflow: liveState(
      "guided-questions-live-catalog",
      ['ul[aria-label="Guided questions"] .evidence-card'],
      ["Guided questions catalog unavailable from this source."],
      [
        {
          selector: ".page > .empty.mt",
          exactText: "No guided questions are available from this source yet.",
        },
      ],
      routeOwnership(getResponse("/api/v0/query-playbooks")),
    ),
  },
  {
    path: "/profile",
    label: "Profile",
    area: "system",
    authMode: "browser_session",
    workflow: {
      id: "profile-current-session",
      kind: "state",
      anySelectors: ['tr[aria-current="true"]', ".empty-note"],
      requiredResponses: [
        getResponse("/api/v0/auth/profile"),
        getResponse("/api/v0/auth/sessions"),
        getResponse("/api/v0/auth/local/api-tokens"),
      ],
      forbiddenText: "Profile unavailable from this source.",
    },
  },
  {
    path: "/admin",
    label: "Admin",
    area: "system",
    authMode: "browser_session",
    workflow: {
      id: "admin-sign-in-policy-tab",
      kind: "click",
      firstUsefulSelector: "#identity-access-tab-sign-in-policy",
      role: "tab",
      name: "Sign-in policy",
      outcomeSelector: "#identity-access-panel-sign-in-policy",
      loadedStateSelector: "#policy-require-sso",
      expectedRequestPath: "/api/v0/auth/admin/sign-in-policy",
      expectedRequestMethod: "GET",
      acceptedResponseStatuses: [200],
      forbiddenText: "Sign-in policy unavailable from this source.",
    },
  },
];
