// api/demoSbomData.ts
// Synthetic wire-faithful datasets for the 4 Go supply-chain SBOM endpoints
// (#12782). Covers verified/unverified/parse-only attachments, SLSA provenance
// with materials and config_source, dependency relationships, external
// references, warnings, missing evidence, and sbom_components_current rows.

import { demoDigest } from "./demoFixtures";

export const DEMO_SBOM_DIGEST_CHECKOUT = demoDigest;
export const DEMO_SBOM_DIGEST_PAYMENTS =
  "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
export const DEMO_SBOM_DIGEST_GATEWAY =
  "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc";

export interface DemoSbomAttachmentWireRow {
  readonly artifact_kind: "sbom" | "attestation";
  readonly attachment_id: string;
  readonly attachment_scope: string;
  readonly attachment_status: string;
  readonly canonical_writes: number;
  readonly component_count: number;
  readonly component_evidence?: readonly {
    readonly component_id: string;
    readonly cpe?: string;
    readonly fact_id: string;
    readonly name: string;
    readonly purl?: string;
    readonly version: string;
  }[];
  readonly component_evidence_truncated: boolean;
  readonly dependency_relationship_count: number;
  readonly dependency_relationships?: readonly {
    readonly fact_id: string;
    readonly from_component_id: string;
    readonly relationship_origin: string;
    readonly relationship_type: string;
    readonly to_component_id: string;
  }[];
  readonly dependency_relationships_truncated: boolean;
  readonly document_digest: string;
  readonly document_id: string;
  readonly evidence_fact_ids: readonly string[];
  readonly external_reference_count: number;
  readonly external_references?: readonly {
    readonly component_id: string;
    readonly fact_id: string;
    readonly reference_locator?: string;
    readonly reference_type: string;
    readonly reference_url?: string;
  }[];
  readonly external_references_truncated: boolean;
  readonly format: string;
  readonly missing_evidence?: readonly string[];
  readonly parse_status: string;
  readonly reason: string;
  readonly repository_ids: readonly string[];
  readonly service_ids: readonly string[];
  readonly slsa_provenance_builder_id?: string;
  readonly slsa_provenance_config_source_digest?: Readonly<Record<string, string>>;
  readonly slsa_provenance_config_source_entry_point?: string;
  readonly slsa_provenance_config_source_uri?: string;
  readonly slsa_provenance_material_count: number;
  readonly slsa_provenance_materials?: readonly {
    readonly digest: Readonly<Record<string, string>>;
    readonly uri: string;
  }[];
  readonly slsa_provenance_materials_truncated: boolean;
  readonly slsa_provenance_predicate_type?: string;
  readonly source_confidence: string;
  readonly source_freshness: string;
  readonly spec_version: string;
  readonly subject_digest: string;
  readonly verification_policy?: string;
  readonly verification_status: string;
  readonly warning_summaries?: readonly string[];
  readonly warning_summaries_truncated: boolean;
  readonly warning_summary_count: number;
  readonly workload_ids: readonly string[];
}

export const demoSbomAttachmentRows: readonly DemoSbomAttachmentWireRow[] = [
  {
    attachment_id: "att:checkout:01-sbom",
    subject_digest: DEMO_SBOM_DIGEST_CHECKOUT,
    document_id: "doc:checkout-sbom-spdx",
    document_digest: "sha256:1111111111111111111111111111111111111111111111111111111111111111",
    attachment_status: "attached_verified",
    parse_status: "parsed",
    verification_status: "verified",
    verification_policy: "sigstore-keyless-prod",
    artifact_kind: "sbom",
    format: "spdx",
    spec_version: "2.3",
    reason: "image digest matched checkout deployment evidence and keyless signature verified",
    attachment_scope: "image",
    canonical_writes: 3,
    component_count: 3,
    component_evidence: [
      {
        component_id: "SPDXRef-sample-lib",
        name: "sample-lib",
        version: "1.0.0",
        purl: "pkg:npm/sample-lib@1.0.0",
        fact_id: "fact:sbom:comp:checkout-1",
      },
      {
        component_id: "SPDXRef-left-pad",
        name: "left-pad",
        version: "1.3.0",
        purl: "pkg:npm/left-pad@1.3.0",
        fact_id: "fact:sbom:comp:checkout-2",
      },
      {
        component_id: "SPDXRef-openssl",
        name: "openssl",
        version: "3.1.4-r5",
        purl: "pkg:apk/alpine/openssl@3.1.4-r5",
        cpe: "cpe:2.3:a:openssl:openssl:3.1.4:*:*:*:*:*:*:*",
        fact_id: "fact:sbom:comp:checkout-3",
      },
    ],
    component_evidence_truncated: false,
    dependency_relationship_count: 2,
    dependency_relationships: [
      {
        from_component_id: "SPDXRef-checkout-app",
        to_component_id: "SPDXRef-sample-lib",
        relationship_type: "DEPENDS_ON",
        relationship_origin: "spdx.relationships",
        fact_id: "fact:sbom:rel:checkout-1",
      },
      {
        from_component_id: "SPDXRef-sample-lib",
        to_component_id: "SPDXRef-left-pad",
        relationship_type: "DEPENDS_ON",
        relationship_origin: "spdx.relationships",
        fact_id: "fact:sbom:rel:checkout-2",
      },
    ],
    dependency_relationships_truncated: false,
    external_reference_count: 1,
    external_references: [
      {
        component_id: "SPDXRef-sample-lib",
        reference_type: "vcs",
        reference_url: "https://github.com/sample/sample-lib",
        fact_id: "fact:sbom:extref:checkout-1",
      },
    ],
    external_references_truncated: false,
    slsa_provenance_material_count: 0,
    slsa_provenance_materials_truncated: false,
    repository_ids: ["repository:checkout-service"],
    workload_ids: ["workload:checkout"],
    service_ids: ["service:checkout-service"],
    warning_summary_count: 0,
    warning_summaries_truncated: false,
    evidence_fact_ids: ["fact:att:checkout-sbom-1"],
    source_freshness: "active",
    source_confidence: "high",
  },
  {
    attachment_id: "att:checkout:02-slsa",
    subject_digest: DEMO_SBOM_DIGEST_CHECKOUT,
    document_id: "stmt:checkout-slsa-v1",
    document_digest: "sha256:2222222222222222222222222222222222222222222222222222222222222222",
    attachment_status: "attached_verified",
    parse_status: "parsed",
    verification_status: "verified",
    verification_policy: "slsa-level3-github-actions",
    artifact_kind: "attestation",
    format: "in-toto",
    spec_version: "1.0",
    reason: "SLSA v1.0 provenance signature and GitHub OIDC builder identity verified",
    attachment_scope: "image",
    canonical_writes: 2,
    component_count: 0,
    component_evidence_truncated: false,
    dependency_relationship_count: 0,
    dependency_relationships_truncated: false,
    external_reference_count: 0,
    external_references_truncated: false,
    slsa_provenance_predicate_type: "https://slsa.dev/provenance/v1",
    slsa_provenance_builder_id: "https://github.com/actions/runner/github-hosted",
    slsa_provenance_config_source_uri:
      "git+https://github.com/sample/checkout-service@refs/tags/v1.4.2",
    slsa_provenance_config_source_entry_point: ".github/workflows/release.yml",
    slsa_provenance_config_source_digest: { sha1: "e4a91bc0f8a1234567890abcdef1234567890abc" },
    slsa_provenance_material_count: 2,
    slsa_provenance_materials: [
      {
        uri: "git+https://github.com/sample/checkout-service@refs/tags/v1.4.2",
        digest: { sha1: "e4a91bc0f8a1234567890abcdef1234567890abc" },
      },
      {
        uri: "pkg:oci/node@sha256:9999999999999999999999999999999999999999999999999999999999999999",
        digest: { sha256: "9999999999999999999999999999999999999999999999999999999999999999" },
      },
    ],
    slsa_provenance_materials_truncated: false,
    repository_ids: ["repository:checkout-service"],
    workload_ids: ["workload:checkout"],
    service_ids: ["service:checkout-service"],
    warning_summary_count: 0,
    warning_summaries_truncated: false,
    evidence_fact_ids: ["fact:att:checkout-slsa-1"],
    source_freshness: "active",
    source_confidence: "high",
  },
  {
    attachment_id: "att:gateway:01-sbom",
    subject_digest: DEMO_SBOM_DIGEST_GATEWAY,
    document_id: "doc:gateway-sbom-cdx",
    document_digest: "sha256:3333333333333333333333333333333333333333333333333333333333333333",
    attachment_status: "attached_parse_only",
    parse_status: "parsed_with_warnings",
    verification_status: "not_evaluated",
    artifact_kind: "sbom",
    format: "cyclonedx",
    spec_version: "1.5",
    reason: "parsed CycloneDX document; verification policy not configured for edge registry",
    attachment_scope: "image",
    canonical_writes: 1,
    component_count: 1,
    component_evidence: [
      {
        component_id: "pkg:apk/alpine/musl@1.2.4-r2",
        name: "musl",
        version: "1.2.4-r2",
        purl: "pkg:apk/alpine/musl@1.2.4-r2",
        fact_id: "fact:sbom:comp:gateway-1",
      },
    ],
    component_evidence_truncated: false,
    dependency_relationship_count: 0,
    dependency_relationships_truncated: false,
    external_reference_count: 0,
    external_references_truncated: false,
    slsa_provenance_material_count: 0,
    slsa_provenance_materials_truncated: false,
    repository_ids: ["repository:gateway-edge"],
    workload_ids: [],
    service_ids: ["service:gateway-edge"],
    warning_summaries: ["component supplier missing on 1 CycloneDX component"],
    warning_summary_count: 1,
    warning_summaries_truncated: false,
    evidence_fact_ids: ["fact:att:gateway-sbom-1"],
    missing_evidence: ["image_referrer_evidence", "cosign_bundle"],
    source_freshness: "stale",
    source_confidence: "inferred",
  },
  {
    attachment_id: "att:payments:01-sbom",
    subject_digest: DEMO_SBOM_DIGEST_PAYMENTS,
    document_id: "doc:payments-sbom-cdx",
    document_digest: "sha256:4444444444444444444444444444444444444444444444444444444444444444",
    attachment_status: "attached_verified",
    parse_status: "parsed",
    verification_status: "verified",
    verification_policy: "sigstore-keyless-prod",
    artifact_kind: "sbom",
    format: "cyclonedx",
    spec_version: "1.5",
    reason: "CycloneDX 1.5 SBOM attached to payments-api release digest and verified",
    attachment_scope: "image",
    canonical_writes: 2,
    component_count: 2,
    component_evidence: [
      {
        component_id: "pkg:golang/golang.org/x/net@v0.26.0",
        name: "golang.org/x/net",
        version: "v0.26.0",
        purl: "pkg:golang/golang.org/x/net@v0.26.0",
        fact_id: "fact:sbom:comp:payments-1",
      },
      {
        component_id: "pkg:golang/google.golang.org/grpc@v1.64.0",
        name: "google.golang.org/grpc",
        version: "v1.64.0",
        purl: "pkg:golang/google.golang.org/grpc@v1.64.0",
        fact_id: "fact:sbom:comp:payments-2",
      },
    ],
    component_evidence_truncated: false,
    dependency_relationship_count: 1,
    dependency_relationships: [
      {
        from_component_id: "pkg:golang/google.golang.org/grpc@v1.64.0",
        to_component_id: "pkg:golang/golang.org/x/net@v0.26.0",
        relationship_type: "DEPENDS_ON",
        relationship_origin: "cyclonedx.dependencies",
        fact_id: "fact:sbom:rel:payments-1",
      },
    ],
    dependency_relationships_truncated: false,
    external_reference_count: 1,
    external_references: [
      {
        component_id: "pkg:golang/google.golang.org/grpc@v1.64.0",
        reference_type: "website",
        reference_url: "https://grpc.io",
        fact_id: "fact:sbom:extref:payments-1",
      },
    ],
    external_references_truncated: false,
    slsa_provenance_material_count: 0,
    slsa_provenance_materials_truncated: false,
    repository_ids: ["repository:payments-api"],
    workload_ids: ["workload:payments-api"],
    service_ids: ["service:payments-api"],
    warning_summary_count: 0,
    warning_summaries_truncated: false,
    evidence_fact_ids: ["fact:att:payments-sbom-1"],
    source_freshness: "active",
    source_confidence: "high",
  },
  {
    attachment_id: "att:payments:02-attest",
    subject_digest: DEMO_SBOM_DIGEST_PAYMENTS,
    document_id: "stmt:payments-build-attest",
    document_digest: "sha256:5555555555555555555555555555555555555555555555555555555555555555",
    attachment_status: "attached_unverified",
    parse_status: "parsed",
    verification_status: "unverified",
    verification_policy: "sigstore-keyless-prod",
    artifact_kind: "attestation",
    format: "in-toto",
    spec_version: "1.0",
    reason: "Rekor transparency entry absent for staging signing key",
    attachment_scope: "image",
    canonical_writes: 1,
    component_count: 0,
    component_evidence_truncated: false,
    dependency_relationship_count: 0,
    dependency_relationships_truncated: false,
    external_reference_count: 0,
    external_references_truncated: false,
    slsa_provenance_predicate_type: "https://slsa.dev/provenance/v1",
    slsa_provenance_builder_id: "https://github.com/actions/runner/self-hosted",
    slsa_provenance_material_count: 1,
    slsa_provenance_materials: [
      {
        uri: "git+https://github.com/sample/payments-api@refs/heads/main",
        digest: { sha1: "c0ffee1234567890abcdef1234567890abcdef12" },
      },
    ],
    slsa_provenance_materials_truncated: false,
    repository_ids: ["repository:payments-api"],
    workload_ids: ["workload:payments-api"],
    service_ids: ["service:payments-api"],
    warning_summaries: ["transparency log proof missing"],
    warning_summary_count: 1,
    warning_summaries_truncated: false,
    evidence_fact_ids: ["fact:att:payments-attest-1"],
    missing_evidence: ["rekor_log_entry"],
    source_freshness: "active",
    source_confidence: "medium",
  },
];
