# Generated Specs

This directory holds machine-generated spec shards, readiness weights,
and committed report outputs. Do not edit files here by hand;
regenerate or refit them with their owning tool and verify with the paired
check.

| Path | Produced by | Verified by |
| --- | --- | --- |
| `fact-kind-registry-contracts.d/` | `bash scripts/generate/fact-kind-registry.sh` | `bash scripts/verify/fact-kind-registry.sh` |
| `live-postgres-readiness-weights.v2.json` | `python3 scripts/lib/live_postgres_readiness_weights_refresh.py --schema-version 2` | `python3 scripts/tests/test-live-postgres-readiness-shards.py`, `python3 scripts/tests/test-live-postgres-readiness-refresh-v2.py` |
| `replay-coverage-report.json` | `cd go/tools && go test ./cmd/replay-coverage-gate/ -update-report` | `bash scripts/verify/replay-coverage-gate.sh --blocking` |
