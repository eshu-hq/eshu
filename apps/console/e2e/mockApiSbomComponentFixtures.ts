// e2e/mockApiSbomComponentFixtures.ts
// Synthetic wire-faithful sbom_components_current rows for Playwright E2E (#12782).

import {
  MOCK_SBOM_DIGEST_CHECKOUT,
  MOCK_SBOM_DIGEST_GATEWAY,
  MOCK_SBOM_DIGEST_PAYMENTS,
} from "./mockApiSbomFixtures.ts";

export interface MockSbomComponentRow {
  readonly component_id: string;
  readonly component_key: string;
  readonly component_type: string;
  readonly cpe?: string;
  readonly dependency_scope: string;
  readonly document_id: string;
  readonly ecosystem: string;
  readonly fact_id: string;
  readonly licenses: readonly string[];
  readonly observed_at: string;
  readonly package_id: string;
  readonly package_name: string;
  readonly purl: string;
  readonly repository_ids: readonly string[];
  readonly scope_id: string;
  readonly subject_digest: string;
  readonly supplier_name: string;
  readonly version: string;
  readonly workload_ids: readonly string[];
}

export const MOCK_SBOM_COMPONENTS: readonly MockSbomComponentRow[] = [
  {
    scope_id: "scope:e2e-sbom",
    document_id: "doc:checkout-sbom-spdx",
    component_key: "comp:01-left-pad",
    fact_id: "fact:sbom:comp:checkout-2",
    component_id: "SPDXRef-left-pad",
    purl: "pkg:npm/left-pad@1.3.0",
    package_name: "left-pad",
    ecosystem: "npm",
    version: "1.3.0",
    licenses: ["WTFPL"],
    package_id: "pkg:npm/left-pad",
    component_type: "library",
    dependency_scope: "required",
    supplier_name: "npm community",
    subject_digest: MOCK_SBOM_DIGEST_CHECKOUT,
    repository_ids: ["repository:checkout-service"],
    workload_ids: ["workload:checkout"],
    observed_at: "2026-01-15T12:00:00Z",
  },
  {
    scope_id: "scope:e2e-sbom",
    document_id: "doc:checkout-sbom-spdx",
    component_key: "comp:02-openssl",
    fact_id: "fact:sbom:comp:checkout-3",
    component_id: "SPDXRef-openssl",
    purl: "pkg:apk/alpine/openssl@3.1.4-r5",
    package_name: "openssl",
    ecosystem: "apk",
    version: "3.1.4-r5",
    licenses: ["Apache-2.0"],
    package_id: "pkg:apk/alpine/openssl",
    cpe: "cpe:2.3:a:openssl:openssl:3.1.4:*:*:*:*:*:*:*",
    component_type: "library",
    dependency_scope: "required",
    supplier_name: "Alpine Linux",
    subject_digest: MOCK_SBOM_DIGEST_CHECKOUT,
    repository_ids: ["repository:checkout-service"],
    workload_ids: ["workload:checkout"],
    observed_at: "2026-01-15T12:00:00Z",
  },
  {
    scope_id: "scope:e2e-sbom",
    document_id: "doc:checkout-sbom-spdx",
    component_key: "comp:03-sample-lib",
    fact_id: "fact:sbom:comp:checkout-1",
    component_id: "SPDXRef-sample-lib",
    purl: "pkg:npm/sample-lib@1.0.0",
    package_name: "sample-lib",
    ecosystem: "npm",
    version: "1.0.0",
    licenses: ["MIT"],
    package_id: "pkg:npm/sample-lib",
    component_type: "library",
    dependency_scope: "required",
    supplier_name: "Sample Org",
    subject_digest: MOCK_SBOM_DIGEST_CHECKOUT,
    repository_ids: ["repository:checkout-service"],
    workload_ids: ["workload:checkout"],
    observed_at: "2026-01-15T12:00:00Z",
  },
  {
    scope_id: "scope:e2e-sbom",
    document_id: "doc:gateway-sbom-cdx",
    component_key: "comp:01-musl",
    fact_id: "fact:sbom:comp:gateway-1",
    component_id: "pkg:apk/alpine/musl@1.2.4-r2",
    purl: "pkg:apk/alpine/musl@1.2.4-r2",
    package_name: "musl",
    ecosystem: "apk",
    version: "1.2.4-r2",
    licenses: ["MIT"],
    package_id: "pkg:apk/alpine/musl",
    component_type: "library",
    dependency_scope: "required",
    supplier_name: "Alpine Linux",
    subject_digest: MOCK_SBOM_DIGEST_GATEWAY,
    repository_ids: ["repository:gateway-edge"],
    workload_ids: [],
    observed_at: "2026-01-14T08:30:00Z",
  },
  {
    scope_id: "scope:e2e-sbom",
    document_id: "doc:payments-sbom-cdx",
    component_key: "comp:01-x-net",
    fact_id: "fact:sbom:comp:payments-1",
    component_id: "pkg:golang/golang.org/x/net@v0.26.0",
    purl: "pkg:golang/golang.org/x/net@v0.26.0",
    package_name: "golang.org/x/net",
    ecosystem: "golang",
    version: "v0.26.0",
    licenses: ["BSD-3-Clause"],
    package_id: "pkg:golang/golang.org/x/net",
    component_type: "library",
    dependency_scope: "required",
    supplier_name: "The Go Authors",
    subject_digest: MOCK_SBOM_DIGEST_PAYMENTS,
    repository_ids: ["repository:payments-api"],
    workload_ids: ["workload:payments-api"],
    observed_at: "2026-01-15T11:45:00Z",
  },
  {
    scope_id: "scope:e2e-sbom",
    document_id: "doc:payments-sbom-cdx",
    component_key: "comp:02-grpc",
    fact_id: "fact:sbom:comp:payments-2",
    component_id: "pkg:golang/google.golang.org/grpc@v1.64.0",
    purl: "pkg:golang/google.golang.org/grpc@v1.64.0",
    package_name: "google.golang.org/grpc",
    ecosystem: "golang",
    version: "v1.64.0",
    licenses: ["Apache-2.0"],
    package_id: "pkg:golang/google.golang.org/grpc",
    component_type: "library",
    dependency_scope: "required",
    supplier_name: "gRPC Authors",
    subject_digest: MOCK_SBOM_DIGEST_PAYMENTS,
    repository_ids: ["repository:payments-api"],
    workload_ids: ["workload:payments-api"],
    observed_at: "2026-01-15T11:45:00Z",
  },
];
