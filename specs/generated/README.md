# Generated Specs

This directory holds machine-generated spec shards, weight/calibration
artifacts, and committed report outputs. Do not edit files here by hand;
regenerate or refit them with their owning tool and verify with the paired
check.

| Path | Produced by | Verified by |
| --- | --- | --- |
| `fact-kind-registry-contracts.d/` | `bash scripts/generate/fact-kind-registry.sh` | `bash scripts/verify/fact-kind-registry.sh` |
| `live-postgres-readiness-weights.v*.json` | `python3 scripts/lib/live_postgres_readiness_weights_refresh.py` | `python3 scripts/tests/test-live-postgres-readiness-shards.py`, `python3 scripts/tests/test-live-postgres-readiness-refresh-v2.py` |
| `live-postgres-readiness-calibration.v1.json` | Frozen reviewed snapshot (`docs/internal/live-postgres-readiness-calibration.md`) | `python3 scripts/tests/test-live-postgres-readiness-calibration.py` |
| `replay-coverage-report.json` | `cd go/tools && go test ./cmd/replay-coverage-gate/ -update-report` | `bash scripts/verify/replay-coverage-gate.sh --blocking` |
