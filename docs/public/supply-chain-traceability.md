# Supply-Chain Traceability

Eshu traces a vulnerability from a published CVE all the way to a running
workload, and refuses to publish an impact finding until it owns the evidence
that connects them. The join to a running workload holds only when the image
digest is known and joins through CI deployment evidence or a digest-matched
ECS, Lambda, or Kubernetes `RUNS_IMAGE` edge; EC2 and host-package evidence,
ECS images outside ECR, and Kubernetes images from a registry Eshu never
collected stop at the last joined step.

```text
CVE
  -> advisory (CISA KEV, FIRST EPSS, OSV, NVD)
  -> package (npm, PyPI, Go, Maven, NuGet, Composer, RubyGems, Cargo,
              Swift, Pub, Hex, and OS apk/dpkg/rpm)
  -> manifest -> lockfile
  -> registry metadata
  -> container registry (ECR, GHCR, Docker Hub, Harbor, GAR, ACR, JFrog)
  -> image identity (digest-first)
  -> SBOM (CycloneDX, SPDX, in-toto, OCI referrers)
  -> deployment -> workload
  -> impact finding
```

RPM image package extraction supports SQLite, NDB, and legacy Berkeley DB
installed databases in the scanner worker (rejecting databases larger than
64 MiB before allocation with a resource-limit warning). `ID=rhel` and
`ID=amzn` map to Red Hat and Amazon Linux advisory families; SLES (`ID=sles`)
extracts inventory while vendor advisory correlation fails closed with a
warning. A package receives a vendor advisory source only with a matching
package-level repository-origin binding.

Current coverage limits:

- **RPM scanner-worker support** is implemented in code, but live deployed RPM
  coverage is not yet promoted to general availability.
- **Runtime instance counts** return live counts for Kubernetes where measured;
  ECS declaration-bound services carry a truth-tiered status without live
  running-task counts until workload-to-ECS binding is unambiguous.

## Differentiated Claims

1. **Owned evidence is required.** The reducer refuses to publish an impact
   finding from CVSS, EPSS, KEV, or a product-only CPE alone. Use the
   [Vulnerability Scanner Read Contract](reference/standalone-vulnerability-scanner-boundary.md#vulnerability-scanner-read-contract-get_vulnerability_scanner_read_contract)
   to inspect what Eshu will admit, refuse, or mark partial before querying.
2. **SBOM-to-image attachment requires subject-digest evidence**, not SBOM
   presence. An SBOM whose subject digest does not match an owned image
   identity does not attach.
3. **Reachability is per-ecosystem and honestly gated.** Go reachability
   (govulncheck) is always on; Python, TypeScript, and JavaScript value-flow
   reachability is opt-in behind
   `ESHU_EMIT_DATAFLOW`;
   JVM reachability is bounded. See
   [Vulnerability Scanner Confidence Matrix](reference/standalone-vulnerability-scanner-boundary.md#confidence-matrix-and-reachability-maturity).

## Surfaces And Readiness

| Surface / capability | State / contract | Reference |
| --- | --- | --- |
| Advisory sources (KEV, EPSS, OSV, NVD) | Source facts with provenance and freshness | [Security Intelligence](reference/security-intelligence.md) |
| Read contract & impact findings | Admitted/refused/partial contract, suppression, reachability | [Read Contract](reference/standalone-vulnerability-scanner-boundary.md#vulnerability-scanner-read-contract-get_vulnerability_scanner_read_contract), [MCP Reference](reference/mcp-reference.md) |
| Secret scanning & SARIF v2.1.0 export | Redacted secret findings; GitHub/GitLab/IDE/SIEM SARIF | [Hardcoded Secrets](reference/secrets-iam-posture-collector-contract.md#hardcoded-secrets-investigation-securityhardcoded_secrets), [SARIF Export](reference/standalone-vulnerability-scanner-boundary.md#sarif-export-and-cli-scanner-contract) |
| Go reachability (govulncheck) | Always on | [Confidence Matrix](reference/standalone-vulnerability-scanner-boundary.md#confidence-matrix-and-reachability-maturity) |
| Python / TS / JS value-flow reachability | Preview, opt-in (`ESHU_EMIT_DATAFLOW`) | Value-Flow Emission |
| JVM reachability | Bounded (partial coverage) | [Confidence Matrix](reference/standalone-vulnerability-scanner-boundary.md#confidence-matrix-and-reachability-maturity) |
| AWS cloud posture | `implemented` (production-promoted; `aws_resource_materialization`) | [Collector And Reducer Readiness](reference/collector-reducer-readiness.md) |
| GCP / Azure cloud posture | `gated` | [Roadmap](roadmap.md#promotion-readiness) |
| Kubernetes-live cloud posture | `foundation_only` | [Roadmap](roadmap.md#promotion-readiness) |

**Cloud posture caveat:** AWS is the production-promoted cloud posture surface
today (`aws_resource_materialization`). GCP, Azure, EC2-instance, Kubernetes,
and security-group node materializers remain gated or foundation-only on the
public [roadmap](roadmap.md).

## End-To-End Synthetic Demo Runbook

The synthetic corpus in
[`examples/supply-chain-demo/`](https://github.com/eshu-hq/eshu/tree/main/examples/supply-chain-demo)
exercises the chain deterministically with synthetic package
`synthetic-vulnerable-npm` and synthetic advisory `CVE-2026-SYNTHETIC-NPM` /
`GHSA-synthetic-npm-0001` (no real CVEs, registries, or credentials).

### What runs offline vs what needs the stack

| Step | Offline? | Why |
| --- | --- | --- |
| Repository scan (`eshu vuln-scan repo app`) | **Yes** | Boots a local owner and reads the manifest and lockfile. |
| Missing-evidence refusal (`eshu vuln-scan repo missing-evidence`) | **Yes** | Refuses promotion without owned advisory facts (`evidence_incomplete`, exit `4`). |
| SARIF / VEX export | **Yes** | Renders the scan's finding set. |
| Promoted CVE finding (`ready_with_findings`) | **No** | Requires owned advisory facts seeded via Compose/collectors. |
| Image digest → SBOM subject attachment → workload → impact | **No** | Requires Compose stack, registry/SBOM facts, and workload correlation. |

### Part A — Offline scan, refusal, and SARIF

Install standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli)
(`curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh | sh`)
and run from the `eshu` repository root:

```bash
eshu vuln-scan repo examples/supply-chain-demo/app --json
eshu vuln-scan repo examples/supply-chain-demo/missing-evidence --json
echo "exit code: $?"
eshu vuln-scan repo examples/supply-chain-demo/app --export sarif > app.sarif.json
```

Offline without advisory facts, `app/` reports advisory evidence not owned, and
`missing-evidence/` returns `evidence_incomplete` with
`missing_evidence: ["advisory_sources"]` (exit code `4`). The offline CLI
contract (`app/` exiting `3` with `ready_with_findings` when advisory evidence
is present, and `missing-evidence/` exiting `4`) is guarded in
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli); core reducer supply-chain
materialization is guarded by:

```bash
cd go && go test ./internal/reducer/supplychain/... -count=1
```

### Part B — Full chain (Compose + seeded facts + localhost TLS OCI)

1. Start [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md).
2. Build the synthetic image (or use the `workflow_dispatch` template in
   `examples/supply-chain-demo/ci/build-image-and-sbom.yml` with
   `anchore/sbom-action` and `cosign`):

   ```bash
   docker build -f examples/supply-chain-demo/Dockerfile \
     -t synthetic-supply-chain-demo-app:1.0.0 examples/supply-chain-demo
   docker image inspect synthetic-supply-chain-demo-app:1.0.0 \
     --format '{{ index .RepoDigests 0 }}'
   ```

3. Seed `vulnerability.advisory`, `package.registry`, and `package.consumption`
   facts (in production these come from advisory and package collectors),
   update `sbom/app.cdx.json` with the image's subject digest, attach the SBOM
   as an OCI referrer, and correlate a workload. Query via CLI/MCP to see
   `ready_with_findings` with `CVE-2026-SYNTHETIC-NPM`, dependency path, image
   digest, and workload.

### Proof scripts (run from the `eshu` repository root)

- **Sanitized fixture check (no Compose):**

  ```bash
  examples/supply-chain-demo/test/verify-full-chain-proof-output.sh
  examples/supply-chain-demo/scripts/full-chain-proof.sh --verify-fixture-only
  ```

- **Full-chain stack proof** (live Compose repo-to-workload + seeded
  image-identity reducer + localhost TLS OCI collector, emitting p95 timing
  rows):

  ```bash
  examples/supply-chain-demo/scripts/full-chain-proof.sh
  ```

- **Image-identity (`image_ref`) reducer hop** (tier-1 SQL seed
  `scripts/seed-image-identity-facts.sql` populating
  `oci_registry.image_manifest`, `sbom.document`/`sbom.component`,
  `attestation.statement`, and `vulnerability.cve`/`vulnerability.affected_package`
  against `demo.invalid/vuln-demo-app@sha256:1111…1111` so reducers derive
  `reducer_container_image_identity`, `reducer_sbom_attestation_attachment`,
  and `reducer_supply_chain_impact_finding`):

  ```bash
  examples/supply-chain-demo/scripts/run-image-identity-proof.sh
  cd go && go test ./internal/reducer \
    -run TestBuildSupplyChainImpactFindingsDemoImageIdentityHop -count=1
  ```

- **Localhost TLS OCI transport proof (no cloud account)**: mints an ephemeral
  CA + cert, starts `registry:2` on `127.0.0.1`, pushes via `oras` (or
  `docker push`), and runs `TestLiveLocalTLSRegistryImageIdentity` trusting the
  ephemeral CA via `tls_ca_cert_path` (with negative proof
  `TestSourceRejectsLocalTLSRegistryWithoutCustomCA`):

  ```bash
  examples/supply-chain-demo/scripts/run-oci-localtls-identity-proof.sh
  ```

When presenting a live walkthrough, keep the scope explicit: distinguish
synthetic offline scans, fixture-only checks (`--verify-fixture-only`), seeded
reducer proofs, and live stack runs, and never show private registry hosts or
credentials.

## Related

- [Security Intelligence](reference/security-intelligence.md)
- [Vulnerability Scanner Confidence Matrix](reference/standalone-vulnerability-scanner-boundary.md#confidence-matrix-and-reachability-maturity)
- [Collector And Reducer Readiness](reference/collector-reducer-readiness.md)
- [Environment Collectors](reference/environment-variables.md#subsystem-contracts)
- [Roadmap](roadmap.md)
