// api/demoFindingsScanningData.ts
// Synthetic wire-faithful code scanning & metadata-only secret scanning alert
// datasets (#12791). Secret scanning rows strictly obey the metadata-only
// invariant (no raw secrets, snippets, or dismissal comments).

export interface DemoCodeScanningAlertWireRow {
  readonly alert_key: string;
  readonly category: string;
  readonly closed_at?: string;
  readonly commit_sha: string;
  readonly cwes: readonly string[];
  readonly dismissed_reason?: string;
  readonly end_line?: number;
  readonly fact_id: string;
  readonly file_path: string;
  readonly observed_at: string;
  readonly provider: string;
  readonly provider_alert_id: string;
  readonly provider_alert_number: number;
  readonly provider_created_at: string;
  readonly provider_repository_id: string;
  readonly provider_updated_at: string;
  readonly ref: string;
  readonly repository_id: string;
  readonly repository_name: string;
  readonly rule_id: string;
  readonly rule_name: string;
  readonly rule_severity: string;
  readonly scope_id: string;
  readonly severity: string;
  readonly source_url: string;
  readonly start_line: number;
  readonly state: string;
  readonly tool_name: string;
  readonly tool_version: string;
}

export interface DemoSecretScanningAlertWireRow {
  readonly alert_key: string;
  readonly closed_at?: string;
  readonly commit_sha: string;
  readonly end_line?: number;
  readonly fact_id: string;
  readonly file_path: string;
  readonly location_type: string;
  readonly multi_repo: boolean;
  readonly observed_at: string;
  readonly provider: string;
  readonly provider_alert_id: string;
  readonly provider_alert_number: number;
  readonly provider_created_at: string;
  readonly provider_repository_id: string;
  readonly provider_updated_at: string;
  readonly publicly_leaked: boolean;
  readonly push_protection_bypassed: boolean;
  readonly ref: string;
  readonly repository_id: string;
  readonly repository_name: string;
  readonly resolution?: string;
  readonly scope_id: string;
  readonly secret_type: string;
  readonly secret_type_display_name: string;
  readonly source_url: string;
  readonly start_line?: number;
  readonly state: string;
  readonly validity: string;
}

export const demoCodeScanningAlertRows: readonly DemoCodeScanningAlertWireRow[] = [
  {
    scope_id: "scope:demo-scanning",
    provider: "github",
    repository_id: "repository:checkout-service",
    repository_name: "sample/checkout-service",
    alert_key: "cs:checkout:101",
    fact_id: "fact:cs:checkout:101",
    provider_repository_id: "gh:repo:1001",
    provider_alert_id: "101",
    provider_alert_number: 101,
    state: "open",
    severity: "critical",
    rule_id: "js/sql-injection",
    rule_name: "Database query built from user-controlled sources",
    rule_severity: "error",
    cwes: ["CWE-89"],
    tool_name: "CodeQL",
    tool_version: "2.18.0",
    category: "security/javascript",
    file_path: "src/orders/query.ts",
    start_line: 84,
    end_line: 91,
    commit_sha: "e4a91bc0f8a1234567890abcdef1234567890abc",
    ref: "refs/heads/main",
    source_url: "https://github.com/sample/checkout-service/security/code-scanning/101",
    provider_created_at: "2026-01-12T10:00:00Z",
    provider_updated_at: "2026-01-15T14:20:00Z",
    observed_at: "2026-01-15T14:30:00Z",
  },
  {
    scope_id: "scope:demo-scanning",
    provider: "github",
    repository_id: "repository:payments-api",
    repository_name: "sample/payments-api",
    alert_key: "cs:payments:204",
    fact_id: "fact:cs:payments:204",
    provider_repository_id: "gh:repo:1002",
    provider_alert_id: "204",
    provider_alert_number: 204,
    state: "open",
    severity: "high",
    rule_id: "go/ssrf",
    rule_name: "Uncontrolled data used in network request",
    rule_severity: "error",
    cwes: ["CWE-918"],
    tool_name: "CodeQL",
    tool_version: "2.18.0",
    category: "security/go",
    file_path: "internal/webhooks/dispatch.go",
    start_line: 142,
    end_line: 150,
    commit_sha: "c0ffee1234567890abcdef1234567890abcdef12",
    ref: "refs/heads/main",
    source_url: "https://github.com/sample/payments-api/security/code-scanning/204",
    provider_created_at: "2026-01-11T09:15:00Z",
    provider_updated_at: "2026-01-15T11:05:00Z",
    observed_at: "2026-01-15T14:30:00Z",
  },
  {
    scope_id: "scope:demo-scanning",
    provider: "github",
    repository_id: "repository:checkout-service",
    repository_name: "sample/checkout-service",
    alert_key: "cs:checkout:102",
    fact_id: "fact:cs:checkout:102",
    provider_repository_id: "gh:repo:1001",
    provider_alert_id: "102",
    provider_alert_number: 102,
    state: "open",
    severity: "medium",
    rule_id: "js/xss-through-dom",
    rule_name: "DOM text reinterpreted as HTML",
    rule_severity: "warning",
    cwes: ["CWE-79"],
    tool_name: "Semgrep",
    tool_version: "1.95.0",
    category: "security/javascript",
    file_path: "src/ui/receiptPreview.ts",
    start_line: 47,
    end_line: 52,
    commit_sha: "e4a91bc0f8a1234567890abcdef1234567890abc",
    ref: "refs/heads/main",
    source_url: "https://github.com/sample/checkout-service/security/code-scanning/102",
    provider_created_at: "2026-01-10T12:00:00Z",
    provider_updated_at: "2026-01-14T18:00:00Z",
    observed_at: "2026-01-15T14:30:00Z",
  },
  {
    scope_id: "scope:demo-scanning",
    provider: "github",
    repository_id: "repository:payments-api",
    repository_name: "sample/payments-api",
    alert_key: "cs:payments:189",
    fact_id: "fact:cs:payments:189",
    provider_repository_id: "gh:repo:1002",
    provider_alert_id: "189",
    provider_alert_number: 189,
    state: "dismissed",
    severity: "low",
    rule_id: "go/weak-crypto",
    rule_name: "Use of a weak cryptographic hash",
    rule_severity: "note",
    cwes: ["CWE-328"],
    tool_name: "CodeQL",
    tool_version: "2.18.0",
    category: "security/go",
    dismissed_reason: "used_in_tests",
    file_path: "internal/hash/fixture_test.go",
    start_line: 22,
    end_line: 25,
    commit_sha: "a1b2c3d4e5f67890abcdef1234567890abcdef12",
    ref: "refs/heads/main",
    source_url: "https://github.com/sample/payments-api/security/code-scanning/189",
    provider_created_at: "2026-01-03T07:00:00Z",
    provider_updated_at: "2026-01-13T10:00:00Z",
    closed_at: "2026-01-13T10:00:00Z",
    observed_at: "2026-01-15T14:30:00Z",
  },
];

export const demoSecretScanningAlertRows: readonly DemoSecretScanningAlertWireRow[] = [
  {
    scope_id: "scope:demo-scanning",
    provider: "github",
    repository_id: "repository:checkout-service",
    repository_name: "sample/checkout-service",
    alert_key: "ss:checkout:11",
    fact_id: "fact:ss:checkout:11",
    provider_repository_id: "gh:repo:1001",
    provider_alert_id: "11",
    provider_alert_number: 11,
    state: "open",
    secret_type: "aws_access_key_id",
    secret_type_display_name: "AWS Access Key ID",
    validity: "active",
    push_protection_bypassed: true,
    publicly_leaked: true,
    multi_repo: false,
    location_type: "commit",
    file_path: "scripts/deploy-stage.sh",
    start_line: 19,
    end_line: 19,
    commit_sha: "deadbeef1234567890abcdef1234567890abcdef",
    ref: "refs/heads/main",
    source_url: "https://github.com/sample/checkout-service/security/secret-scanning/11",
    provider_created_at: "2026-01-15T08:00:00Z",
    provider_updated_at: "2026-01-15T13:45:00Z",
    observed_at: "2026-01-15T14:30:00Z",
  },
  {
    scope_id: "scope:demo-scanning",
    provider: "github",
    repository_id: "repository:payments-api",
    repository_name: "sample/payments-api",
    alert_key: "ss:payments:22",
    fact_id: "fact:ss:payments:22",
    provider_repository_id: "gh:repo:1002",
    provider_alert_id: "22",
    provider_alert_number: 22,
    state: "open",
    secret_type: "stripe_api_key",
    secret_type_display_name: "Stripe API Key",
    validity: "unknown",
    push_protection_bypassed: false,
    publicly_leaked: false,
    multi_repo: true,
    location_type: "commit",
    file_path: "config/dev.env.example",
    start_line: 7,
    end_line: 7,
    commit_sha: "beefcafe1234567890abcdef1234567890abcdef",
    ref: "refs/heads/main",
    source_url: "https://github.com/sample/payments-api/security/secret-scanning/22",
    provider_created_at: "2026-01-14T15:10:00Z",
    provider_updated_at: "2026-01-15T09:30:00Z",
    observed_at: "2026-01-15T14:30:00Z",
  },
  {
    scope_id: "scope:demo-scanning",
    provider: "github",
    repository_id: "repository:checkout-service",
    repository_name: "sample/checkout-service",
    alert_key: "ss:checkout:09",
    fact_id: "fact:ss:checkout:09",
    provider_repository_id: "gh:repo:1001",
    provider_alert_id: "9",
    provider_alert_number: 9,
    state: "resolved",
    secret_type: "slack_webhook_url",
    secret_type_display_name: "Slack Incoming Webhook URL",
    validity: "inactive",
    resolution: "revoked",
    push_protection_bypassed: false,
    publicly_leaked: false,
    multi_repo: false,
    location_type: "pull_request_comment",
    file_path: "",
    commit_sha: "",
    ref: "",
    source_url: "https://github.com/sample/checkout-service/security/secret-scanning/9",
    provider_created_at: "2026-01-08T11:00:00Z",
    provider_updated_at: "2026-01-12T17:00:00Z",
    closed_at: "2026-01-12T17:00:00Z",
    observed_at: "2026-01-15T14:30:00Z",
  },
];
