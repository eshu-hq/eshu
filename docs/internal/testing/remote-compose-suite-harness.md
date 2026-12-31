# Remote Compose Suite Harness

> Retired wrapper scripts (`#13376`): the standalone remote Compose suite and
> readback parity wrapper scripts were retired. Use
> `scripts/verify/security-intelligence-release-gate.sh` (see
> [Security Intelligence Release Gate](../gates/security-intelligence-release-gate.md))
> and `scripts/verify/remote-e2e-runtime-state.sh` with
> [Remote Collector E2E](remote-collector-e2e.md) after the representative
> stack is running with pprof enabled.

The aggregate input contracts below remain documented for operator-local runs:

The public-corpus-coverage.json file is aggregate-only. It contains
`ecosystems` and `evidence_families` objects with the same row shape as the E2E
manifest. The file records whether the representative corpus covered npm, Go
modules, PyPI, Maven/Gradle, Composer, RubyGems, Cargo, NuGet, Terraform/IaC,
Kubernetes/IaC, image/SBOM, deployment, vulnerability, observability,
incident, and work-item evidence. Do not derive those rows from repository
count alone; they are part of the recorded corpus contract.

The readback-proof.json file is the public-safe aggregate API/MCP/CLI proof.
Generate it from operator-local bounded readback summaries and keep raw
transcripts outside the repository. Each surface must include status, checked,
failed, truncated, unsupported, missing-evidence, and ambiguous counters. If
the gate runs without this proof, reducer rows that otherwise have source and
reducer counts remain `fail` with an API/MCP readback reason instead of being
treated as clean evidence.
