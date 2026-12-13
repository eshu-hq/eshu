// Security-area routes of the live console catalog (/security through
// /dependencies), split from consoleRouteCatalogSecondaryRoutes.ts to keep
// both under the file-size cap. consoleRouteCatalogSecondaryRoutes.ts spreads
// this list in place, so catalog order is unchanged.
import { type ConsoleRoute, liveState } from "./consoleRouteCatalogTypes";
import { getResponse, routeOwnership } from "./consoleRouteResponseOwnership";

export const securityConsoleRoutes: readonly ConsoleRoute[] = [
  {
    path: "/security",
    label: "Security Command",
    area: "security",
    workflow: {
      id: "security-command-live-workspace",
      kind: "state",
      anySelectors: [".sec-page"],
      requiredResponses: [
        getResponse("/api/v0/security/findings/summary"),
        getResponse("/api/v0/security/findings"),
      ],
      forbiddenSelectors: [".sec-banner-crit"],
    },
  },
  {
    path: "/findings",
    label: "Findings",
    area: "security",
    workflow: {
      id: "findings-live-worklist",
      kind: "state",
      anySelectors: ['.findings-summary[data-source-ready="true"] ~ .panel [data-finding-row]'],
      emptyStates: [
        {
          selector:
            '.findings-summary[data-source-ready="true"] ~ .panel [data-authoritative-empty="true"]',
          exactText: "No findings from this source.",
        },
      ],
      requiredBootstrapResponses: [
        { path: "/api/v0/code/dead-code", method: "POST", acceptedStatuses: [200] },
        {
          path: "/api/v0/supply-chain/impact/findings",
          method: "GET",
          acceptedStatuses: [200],
          query: { impact_status: "affected_exact" },
        },
        {
          path: "/api/v0/supply-chain/impact/findings",
          method: "GET",
          acceptedStatuses: [200],
          query: { impact_status: "affected_derived" },
        },
      ],
      forbiddenSelectors: [".src-err", ".async-guard-error"],
    },
  },
  {
    path: "/vulnerabilities",
    label: "Vulnerabilities",
    area: "security",
    workflow: {
      id: "vulnerabilities-live-tabs",
      kind: "tabs",
      proveVulnerabilityLandingTruth: true,
      tabs: [
        {
          name: "Reachable in services",
          outcomeSelector: ".supply-chain-register-grid",
          forbiddenSelectors: [".async-guard-error"],
        },
        {
          name: "Known intelligence (catalog)",
          outcomeSelector: 'input[aria-label="Search advisories"]',
          requiredBootstrapResponses: [
            getResponse("/api/v0/supply-chain/advisories", { limit: "50" }),
          ],
          forbiddenTexts: ["The vulnerability-intelligence catalog is unavailable"],
        },
      ],
      followLink: {
        selector: 'a[href^="/vulnerabilities/"]',
        expectedPathPrefix: "/vulnerabilities/",
        expectedRequestPathPrefix: "/api/v0/supply-chain/vulnerabilities/",
        expectedRequestMethod: "GET",
        acceptedResponseStatuses: [200],
        outcomeSelector: ".page .kv",
        forbiddenText: "Advisory unavailable",
        forbiddenSelectors: [".src-err"],
      },
    },
  },
  {
    path: "/secrets-iam",
    label: "Secrets & IAM",
    area: "security",
    workflow: {
      id: "secrets-iam-retained-scope",
      kind: "submit",
      fields: [
        {
          requestKey: "scope_id",
          selector: 'input[aria-label="Scope id"]',
          valueEnv: "ESHU_E2E_SECRETS_SCOPE_ID",
        },
      ],
      role: "button",
      name: "Load posture",
      scopeSelector: ".secrets-iam-query",
      expectedRequestPath: "/api/v0/secrets-iam/posture-summary",
      expectedRequestMethod: "GET",
      acceptedResponseStatuses: [200],
      outcomeSelector: ".secrets-iam-truth",
      forbiddenSelectors: [".secrets-iam-page .src-err"],
      forbiddenText: "No secrets/IAM posture data loaded.",
    },
  },
  {
    path: "/sbom",
    label: "SBOM",
    area: "security",
    workflow: liveState(
      "sbom-live-workbench",
      ['[aria-label="SBOM evidence workbench"] tbody .t-name'],
      ["Attachment detail unavailable from this source."],
      [
        {
          selector: '[aria-label="SBOM evidence workbench"] tbody td.empty',
          exactText: "No SBOM/attestation subjects from this source.",
        },
      ],
      routeOwnership(getResponse("/api/v0/supply-chain/sbom-attestations/attachments/inventory")),
    ),
  },
  {
    path: "/exposure",
    label: "Exposure Path",
    area: "security",
    workflow: {
      id: "exposure-path-retained-service",
      kind: "submit",
      fields: [
        {
          selector: 'input[aria-label="Service selection"]',
          valueEnv: "ESHU_E2E_SERVICE_NAME",
        },
      ],
      role: "button",
      name: "Trace ingress",
      scopeSelector: ".exposure-entry-form",
      expectedRequestPath: "/api/v0/entities/resolve",
      expectedRequestMethod: "POST",
      acceptedResponseStatuses: [200],
      outcomeSelector: ".exposure-result",
      additionalOutcomeSelectors: [".exposure-chain-options", ".exposure-ingress-panel"],
      forbiddenSelectors: [".exposure-page .src-err"],
      forbiddenText: "Enter an internet-facing service to trace its ingress chain.",
    },
  },
  {
    path: "/dependencies",
    label: "Dependencies",
    area: "security",
    workflow: liveState(
      "dependencies-live-workbench",
      // The default Repository Graph tab owns the route's first read.
      ['[aria-label="Repository dependency workbench"] tbody .t-name'],
      ["Dependency graph unavailable from this source."],
      [
        {
          selector: '[aria-label="Repository dependency workbench"] tbody td.empty',
          exactText: "No repositories with verified cross-repo edges in this scope yet.",
        },
      ],
      routeOwnership(getResponse("/api/v0/ecosystem/dependency-graph")),
    ),
  },
];
