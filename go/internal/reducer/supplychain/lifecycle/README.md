# lifecycle

Pure Java runtime, servlet container, and framework end-of-life evaluation for
the supply-chain impact reducer (`go/internal/reducer/supplychain/core`), backed
by `go/internal/env/eol`.

## Responsibilities

- Resolve `supplychainmodel.EOLRisk` for Maven coordinates, SBOM components/PURLs,
  SSM host applications (e.g., `apache-tomcat`, `java-11-amazon-corretto`), and
  runtime version declarations.
- Attach `eol_risk` metadata into `reducer_supply_chain_impact_finding` payload
  provenance alongside existing CVE/CPE findings.
- Emit standalone EOL risk finding specs for owned EOL frameworks, servlet
  containers, and Java runtimes when no CVE/GHSA matched in the pass.
