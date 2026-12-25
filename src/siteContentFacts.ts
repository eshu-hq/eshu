/**
 * Single source of truth for verified platform counts, canonical URLs, and
 * Open Graph / Twitter Card metadata shared across index.html and the SPA.
 */
export const siteFacts = {
  siteUrl: "https://geteshu.com",
  canonicalUrl: "https://geteshu.com/",
  docsSiteUrl: "https://docs.geteshu.com/",
  siteName: "Eshu",
  socialPreviewPath: "/brand/eshu-social-preview-1200x630.png",
  socialPreviewUrl: "https://geteshu.com/brand/eshu-social-preview-1200x630.png",
  socialPreviewWidth: 1200,
  socialPreviewHeight: 630,
  socialPreviewAlt:
    "Eshu — self-hosted organizational context graph for code, supply chain, cloud, and runtime",
  pageTitle: "Eshu | Self-hosted context graph for code, supply chain, cloud, and runtime",
  metaDescription:
    "Eshu connects source code, packages, container images, SBOMs, Terraform, Kubernetes, cloud posture, and runtime topology into one self-hosted, evidence-backed graph — served via 228 read-only MCP tools (224 in production profile), standalone eshu-api, eshu-cli, and a 47-page Console. MIT-licensed.",
  ogTitle: "Eshu | Self-hosted context graph from source code to runtime",
  ogDescription:
    "One queryable, evidence-backed graph across 20 programming languages, 9+ IaC formats, built-in Git/IaC intake, and 19 optional + 1 experimental read-only collectors. MIT-licensed, self-hosted, zero vendor telemetry.",
  mcpToolsRegistered: 228,
  mcpToolsProductionProfile: 224,
  httpApiRoutes: 341,
  correlationPipelines: 97,
  consolePages: 47,
  programmingLanguages: 20,
  optionalStandaloneCollectors: 19,
  experimentalCollectors: 1,
  productRepos: 33,
  orgRepos: 38,
  verifiedCapabilities: 206,
  cliCommandFamilies: 38,
} as const;
