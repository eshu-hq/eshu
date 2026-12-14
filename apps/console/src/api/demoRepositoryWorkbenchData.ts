// api/demoRepositoryWorkbenchData.ts
// Deterministic synthetic fixtures for the /repositories workbench doubles
// (#12804), shared by the demo router and the Playwright E2E mock. Pure data
// builders with no imports, so e2e/ can load this module directly. Every id,
// host, and account below is synthetic (example.test / 000000000000).

export interface WireRow {
  readonly [key: string]: unknown;
}

const LANGUAGE_NAMES: readonly string[] = [
  "go",
  "typescript",
  "tsx",
  "javascript",
  "jsx",
  "python",
  "yaml",
  "json",
  "markdown",
  "terraform",
  "hcl",
  "tfvars",
  "dockerfile",
  "shell",
  "sql",
  "java",
  "kotlin",
  "ruby",
  "rust",
  "csharp",
  "php",
  "scala",
  "swift",
  "protobuf",
  "graphql",
  "html",
  "css",
  "scss",
  "toml",
  "makefile",
  "helm",
  "jsonnet",
];

// FAMILIES mirrors Go LanguageFamily (go/internal/query/repository/
// language_inventory.go): ts/js are aliases for their full families.
const FAMILIES: ReadonlyMap<string, readonly string[]> = new Map([
  ["ts", ["typescript", "tsx"]],
  ["typescript", ["typescript", "tsx"]],
  ["js", ["javascript", "jsx"]],
  ["javascript", ["javascript", "jsx"]],
  ["terraform", ["terraform", "hcl", "tfvars"]],
]);

const FIXTURE_TIME = Date.parse("2026-06-01T12:00:00Z");

function iso(offsetMinutes: number): string {
  return new Date(FIXTURE_TIME - offsetMinutes * 60_000).toISOString();
}

// languageFamily normalizes the selector (trim, lowercase) like Go and
// returns its family, or the normalized value as its own single family.
export function languageFamily(language: string): readonly string[] {
  const normalized = language.trim().toLowerCase();
  return FAMILIES.get(normalized) ?? [normalized];
}

export function languageInventoryRows(): readonly WireRow[] {
  return LANGUAGE_NAMES.map((language, index) => ({
    language,
    repository_count: Math.max(1, 12 - (index % 12)),
    file_count: 40 + ((index * 37) % 400),
    last_indexed_at: iso(index * 7),
  }));
}

// repositoryHasLanguage spreads languages across the synthetic repositories
// deterministically so every family has at least one repository.
function repositoryHasLanguage(repoIndex: number, language: string): boolean {
  const languageIndex = LANGUAGE_NAMES.indexOf(language);
  if (languageIndex < 0) return false;
  return languageIndex < 3 || (repoIndex + languageIndex) % 2 === 0;
}

export function repositoriesForLanguage(
  repositories: readonly WireRow[],
  language: string,
): readonly WireRow[] {
  const family = languageFamily(language);
  const rows: WireRow[] = [];
  repositories.forEach((repo, repoIndex) => {
    const languages = family
      .filter((name) => repositoryHasLanguage(repoIndex, name))
      .map((name, i) => ({ language: name, file_count: 5 + ((repoIndex + i) % 9) * 3 }));
    if (languages.length === 0) return;
    rows.push({
      ...repo,
      file_count: languages.reduce((sum, entry) => sum + entry.file_count, 0),
      languages,
      last_indexed_at: iso(repoIndex * 11),
    });
  });
  return rows;
}

const PACKAGES: readonly string[] = [
  "react",
  "react-dom",
  "vite",
  "zod",
  "express",
  "pg",
  "redis",
  "axios",
  "lodash",
  "dayjs",
  "uuid",
  "pino",
  "fastify",
  "graphql",
  "jsonwebtoken",
  "bcrypt",
  "dotenv",
  "cors",
  "helmet",
  "ioredis",
  "kafkajs",
  "prom-client",
  "@opentelemetry/api",
  "@opentelemetry/sdk-node",
  "undici",
  "yaml",
  "semver",
  "commander",
  "chalk",
  "ws",
];

// manifestRows returns one repository's declared dependencies ordered by the
// Go keyset (observed_at DESC, fact_id DESC). Runtime rows come first in time.
export function manifestRows(repositoryId: string): readonly WireRow[] {
  const slug = repositoryId.replace(/^repository:/, "");
  const rows: WireRow[] = [];
  for (let i = 0; i < 60; i += 1) {
    const pkg = PACKAGES[i % PACKAGES.length] ?? "pkg";
    const scope = i < 48 ? "runtime" : i % 2 === 0 ? "dev" : "test";
    rows.push({
      package_name: i < PACKAGES.length ? pkg : `${pkg}-plugin-${i}`,
      declared_range: `^${1 + (i % 5)}.${i % 10}.0`,
      manifest_file: i % 3 === 0 ? "services/api/package.json" : "package.json",
      ecosystem: "npm",
      package_manager: "npm",
      section: scope === "runtime" ? "dependencies" : "devDependencies",
      scope,
      fact_id: `fact:manifest:${slug}:${String(i).padStart(3, "0")}`,
      generation_id: `generation:${slug}:demo`,
      observed_at: iso(i),
    });
  }
  return rows;
}

const INFRA_TYPES: readonly string[] = [
  "aws_lb",
  "aws_ecs_service",
  "aws_rds_cluster",
  "aws_s3_bucket",
  "aws_sqs_queue",
  "aws_iam_role",
  "aws_cloudfront_distribution",
  "aws_elasticache_cluster",
];

export function deployedInfraItems(repositoryId: string): readonly WireRow[] {
  const slug = repositoryId.replace(/^repository:/, "");
  const items: WireRow[] = [];
  for (let i = 0; i < 33; i += 1) {
    const kind =
      i % 11 === 10 ? "dns_record" : i % 5 === 4 ? "terraform_state_resource" : "cloud_resource";
    const type = INFRA_TYPES[i % INFRA_TYPES.length] ?? "aws_resource";
    const uid = `${kind}:${slug}:${String(i).padStart(3, "0")}`;
    items.push(
      kind === "dns_record"
        ? {
            kind,
            uid,
            id: uid,
            name: `${slug}-${i}.example.test`,
            record_name: `${slug}-${i}.example.test`,
            record_type: "A",
            provider: "route53",
            provenance_hops: ["DEPLOYS_FROM", "ROUTES_TO"],
          }
        : {
            kind,
            uid,
            id: uid,
            name: `${slug}-${type.replace(/^aws_/, "")}-${i}`,
            resource_type: type,
            provider: "aws",
            account_id: "000000000000",
            region: i % 2 === 0 ? "us-east-1" : "us-west-2",
            environment: i % 3 === 0 ? "staging" : "prod",
            state: "active",
            provenance_hops: ["DEPLOYS_FROM", "PROVISIONS"],
          },
    );
  }
  return items;
}

export interface TreeNode {
  readonly name: string;
  readonly type: "dir" | "file";
  readonly path: string;
  readonly size?: number;
  readonly language?: string;
  readonly child_count?: number;
}

const ROOT_FILES: readonly TreeNode[] = [
  { name: "README.md", type: "file", path: "README.md", size: 42, language: "markdown" },
  { name: "go.mod", type: "file", path: "go.mod", size: 18, language: "go" },
  { name: "Dockerfile", type: "file", path: "Dockerfile", size: 24, language: "dockerfile" },
];

// treeEntries lists one directory: dirs first, then files, each by path,
// matching the Go tree ordering.
export function treeEntries(dirPath: string): readonly TreeNode[] {
  if (dirPath === "") {
    return [
      { name: "cmd", type: "dir", path: "cmd", child_count: 2 },
      { name: "deploy", type: "dir", path: "deploy", child_count: 3 },
      { name: "internal", type: "dir", path: "internal", child_count: 240 },
      ...ROOT_FILES,
    ];
  }
  if (dirPath === "cmd") {
    return [
      { name: "main.go", type: "file", path: "cmd/main.go", size: 30, language: "go" },
      { name: "server.go", type: "file", path: "cmd/server.go", size: 64, language: "go" },
    ];
  }
  if (dirPath === "deploy") {
    return ["main.tf", "variables.tf", "values.yaml"].map((name) => ({
      name,
      type: "file" as const,
      path: `deploy/${name}`,
      size: 20,
      language: name.endsWith(".tf") ? "terraform" : "yaml",
    }));
  }
  if (dirPath === "internal") {
    return Array.from({ length: 240 }, (_, i) => {
      const name = `handler_${String(i).padStart(3, "0")}.go`;
      return {
        name,
        type: "file" as const,
        path: `internal/${name}`,
        size: 10 + (i % 50),
        language: "go",
      };
    });
  }
  return [];
}

export function treeFileContent(path: string): string | null {
  const parent = path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : "";
  if (!treeEntries(parent).some((entry) => entry.path === path && entry.type === "file")) {
    return null;
  }
  return `// ${path}\n// Synthetic demo fixture content.\npackage demo\n\nfunc Handler() string {\n\treturn "ok"\n}\n`;
}

// The demo serves only the indexed snapshot, so it reports a single indexed
// branch: an unindexed ref would need the Go 409 ref_not_indexed contract.
export const DEMO_BRANCHES: readonly WireRow[] = [
  {
    name: "main",
    head_sha: "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
    is_default: true,
    last_indexed_at: iso(5),
  },
];
