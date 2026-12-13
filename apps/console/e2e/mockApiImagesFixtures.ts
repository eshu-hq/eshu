// e2e/mockApiImagesFixtures.ts
// Wire-faithful synthetic fixtures for all 5 Go container-image routes used by
// Playwright E2E tests. Every row matches Go's exact snake_case wire structs.

export interface MockImageRow {
  readonly artifact_type?: string;
  readonly config_digest: string;
  readonly digest: string;
  readonly id: string;
  readonly media_type: string;
  readonly name: string;
  readonly registry: string;
  readonly repository: string;
  readonly repository_id: string;
  readonly size_bytes: number;
  readonly source_system: string;
  readonly tag: string;
}

export interface MockTagHistoryRow {
  readonly first_observed_at: string;
  readonly identity_strength: string;
  readonly image_ref: string;
  readonly mutated: boolean;
  readonly previous_digest?: string;
  readonly repository_id: string;
  readonly resolved_digest: string;
  readonly tag: string;
  readonly uid: string;
}

export interface MockImageIdentityRow {
  readonly canonical_id: string;
  readonly canonical_writes: number;
  readonly digest: string;
  readonly evidence_fact_ids: readonly string[];
  readonly identity_id: string;
  readonly identity_strength: string;
  readonly image_ref: string;
  readonly missing_evidence: readonly string[];
  readonly outcome: "exact_digest" | "tag_resolved";
  readonly reason: string;
  readonly repository_id: string;
  readonly service_ids: readonly string[];
  readonly source_confidence: string;
  readonly source_freshness: string;
  readonly source_layers: readonly string[];
  readonly source_repository_ids: readonly string[];
  readonly source_revision: string;
  readonly source_revision_provenance: string;
  readonly workload_ids: readonly string[];
}

export const MOCK_IMAGES: readonly MockImageRow[] = [
  {
    id: "oci-image://ghcr.io/sample/checkout-service@sha256:1111aaaa2222bbbb3333cccc4444dddd",
    digest: "sha256:1111aaaa2222bbbb3333cccc4444dddd",
    repository_id: "oci-registry://ghcr.io/sample/checkout-service",
    registry: "ghcr.io",
    repository: "sample/checkout-service",
    name: "checkout-service",
    tag: "1.4.2",
    media_type: "application/vnd.oci.image.manifest.v1+json",
    config_digest: "sha256:cfg1111aaaa2222bbbb",
    size_bytes: 48234496,
    source_system: "oci_registry",
  },
  {
    id: "oci-image://ghcr.io/sample/payments-api@sha256:2222bbbb3333cccc4444dddd5555eeee",
    digest: "sha256:2222bbbb3333cccc4444dddd5555eeee",
    repository_id: "oci-registry://ghcr.io/sample/payments-api",
    registry: "ghcr.io",
    repository: "sample/payments-api",
    name: "payments-api",
    tag: "2.1.0",
    media_type: "application/vnd.oci.image.index.v1+json",
    config_digest: "sha256:cfg2222bbbb3333cccc",
    size_bytes: 63963136,
    source_system: "oci_registry",
  },
  {
    id: "oci-image://registry.example.test/platform/ledger-service@sha256:3333cccc4444dddd5555eeee6666ffff",
    digest: "sha256:3333cccc4444dddd5555eeee6666ffff",
    repository_id: "oci-registry://registry.example.test/platform/ledger-service",
    registry: "registry.example.test",
    repository: "platform/ledger-service",
    name: "ledger-service",
    tag: "latest",
    media_type: "application/vnd.docker.distribution.manifest.v2+json",
    config_digest: "sha256:cfg3333cccc4444dddd",
    size_bytes: 91226112,
    source_system: "oci_registry",
  },
  {
    id: "oci-image://ghcr.io/sample/checkout-service@sha256:4444dddd5555eeee6666ffff77770000",
    digest: "sha256:4444dddd5555eeee6666ffff77770000",
    repository_id: "oci-registry://ghcr.io/sample/checkout-service",
    registry: "ghcr.io",
    repository: "sample/checkout-service",
    name: "checkout-service",
    tag: "",
    media_type: "application/vnd.oci.image.manifest.v1+json",
    artifact_type: "application/vnd.example.sbom+json",
    config_digest: "sha256:cfg4444dddd5555eeee",
    size_bytes: 512000,
    source_system: "oci_registry",
  },
];

export const MOCK_TAG_HISTORY: readonly MockTagHistoryRow[] = [
  {
    uid: "obs:001",
    image_ref: "ghcr.io/sample/checkout-service:1.4.2",
    repository_id: "oci-registry://ghcr.io/sample/checkout-service",
    tag: "1.4.2",
    resolved_digest: "sha256:0000aaaa1111bbbb2222cccc3333dddd",
    mutated: false,
    first_observed_at: "2026-01-10T09:00:00Z",
    identity_strength: "digest_pinned",
  },
  {
    uid: "obs:002",
    image_ref: "ghcr.io/sample/checkout-service:1.4.2",
    repository_id: "oci-registry://ghcr.io/sample/checkout-service",
    tag: "1.4.2",
    resolved_digest: "sha256:1111aaaa2222bbbb3333cccc4444dddd",
    previous_digest: "sha256:0000aaaa1111bbbb2222cccc3333dddd",
    mutated: true,
    first_observed_at: "2026-01-14T16:30:00Z",
    identity_strength: "digest_pinned",
  },
  {
    uid: "obs:003",
    image_ref: "registry.example.test/platform/ledger-service:latest",
    repository_id: "oci-registry://registry.example.test/platform/ledger-service",
    tag: "latest",
    resolved_digest: "sha256:2999cccc4444dddd5555eeee6666ffff",
    mutated: false,
    first_observed_at: "2026-01-05T11:15:00Z",
    identity_strength: "mutable_tag",
  },
  {
    uid: "obs:004",
    image_ref: "registry.example.test/platform/ledger-service:latest",
    repository_id: "oci-registry://registry.example.test/platform/ledger-service",
    tag: "latest",
    resolved_digest: "sha256:3333cccc4444dddd5555eeee6666ffff",
    previous_digest: "sha256:2999cccc4444dddd5555eeee6666ffff",
    mutated: true,
    first_observed_at: "2026-01-15T08:45:00Z",
    identity_strength: "mutable_tag",
  },
];

export const MOCK_IMAGE_IDENTITIES: readonly MockImageIdentityRow[] = [
  {
    identity_id: "imgid:001",
    digest: "sha256:1111aaaa2222bbbb3333cccc4444dddd",
    image_ref: "ghcr.io/sample/checkout-service:1.4.2",
    repository_id: "oci-registry://ghcr.io/sample/checkout-service",
    source_repository_ids: ["repository:checkout-service"],
    source_revision: "abc123def4567890",
    source_revision_provenance: "oci_config_source_label",
    workload_ids: ["workload:checkout-service"],
    service_ids: ["service:checkout-service"],
    outcome: "exact_digest",
    reason: "OCI manifest digest matched deployed container status and image config source label.",
    identity_strength: "digest_pinned",
    canonical_id:
      "oci-image://ghcr.io/sample/checkout-service@sha256:1111aaaa2222bbbb3333cccc4444dddd",
    canonical_writes: 3,
    source_layers: ["oci_registry", "kubernetes", "github_actions"],
    evidence_fact_ids: [
      "fact:oci:manifest:checkout",
      "fact:k8s:pod:checkout",
      "fact:ci:build:checkout",
    ],
    missing_evidence: [],
    source_freshness: "active",
    source_confidence: "high",
  },
  {
    identity_id: "imgid:002",
    digest: "sha256:2222bbbb3333cccc4444dddd5555eeee",
    image_ref: "ghcr.io/sample/payments-api:2.1.0",
    repository_id: "oci-registry://ghcr.io/sample/payments-api",
    source_repository_ids: ["repository:payments-api"],
    source_revision: "def456abc7890123",
    source_revision_provenance: "ci_run_commit",
    workload_ids: ["workload:payments-api"],
    service_ids: ["payments-api"],
    outcome: "exact_digest",
    reason: "Digest pinned in deployment spec; source revision resolved via CI run commit.",
    identity_strength: "digest_pinned",
    canonical_id: "oci-image://ghcr.io/sample/payments-api@sha256:2222bbbb3333cccc4444dddd5555eeee",
    canonical_writes: 2,
    source_layers: ["oci_registry", "kubernetes", "github_actions"],
    evidence_fact_ids: ["fact:oci:manifest:payments", "fact:ci:run:payments"],
    missing_evidence: ["oci_config_source_label"],
    source_freshness: "active",
    source_confidence: "medium",
  },
  {
    identity_id: "imgid:003",
    digest: "sha256:3333cccc4444dddd5555eeee6666ffff",
    image_ref: "registry.example.test/platform/ledger-service:latest",
    repository_id: "oci-registry://registry.example.test/platform/ledger-service",
    source_repository_ids: ["repository:ledger-service"],
    source_revision: "",
    source_revision_provenance: "",
    workload_ids: ["workload:ledger-service"],
    service_ids: ["ledger-service"],
    outcome: "tag_resolved",
    reason:
      "Mutable :latest tag resolved to latest observed registry digest; no source revision label.",
    identity_strength: "mutable_tag",
    canonical_id:
      "oci-image://registry.example.test/platform/ledger-service@sha256:3333cccc4444dddd5555eeee6666ffff",
    canonical_writes: 1,
    source_layers: ["oci_registry", "kubernetes"],
    evidence_fact_ids: ["fact:oci:tag:ledger:latest"],
    missing_evidence: ["oci_config_source_label", "ci_build_provenance"],
    source_freshness: "active",
    source_confidence: "low",
  },
];
