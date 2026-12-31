#!/usr/bin/env python3
"""Reviewed literal templates for the replay-tier route contract."""

WORKFLOW_CONTROL_LINES = """
name: Replay
on:
  workflow_call:
    inputs:
      plan_jobs:
        required: true
        type: string
      plan_gates:
        required: true
        type: string
      plan_mode:
        required: true
        type: string
  push:
    branches: [main]
  workflow_dispatch:
    inputs:
      task:
        description: Replay suite to run
        required: false
        default: "all"
        type: choice
        options:
          - all
          - coverage
          - tier
concurrency:
  group: ci-leaf-replay-${{ github.event_name }}-${{ github.ref }}
  cancel-in-progress: ${{ github.event_name == 'pull_request' || (github.event_name == 'push' && github.ref == 'refs/heads/main') }}
permissions:
  contents: read
env:
  CGO_CFLAGS: "-O2 -g -std=gnu17"
jobs:
  changes:
    if: ${{ github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'changes') }}
    name: Detect replay changes
    timeout-minutes: 5
    runs-on: ubuntu-24.04
    outputs:
      coverage: ${{ steps.filter.outputs.coverage }}
      tier: ${{ steps.filter.outputs.tier }}
    steps:
      - name: Checkout repository
        if: ${{ github.event_name == 'push' || github.event_name == 'pull_request' }}
        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          fetch-depth: 2
      - name: Filter changed replay paths
        id: filter
        if: ${{ github.event_name == 'push' || github.event_name == 'pull_request' }}
        uses: dorny/paths-filter@ceb8a2b8f2d89434be7ff52d3de7ec3738c5cc9d # v4.0.3
        with:
          predicate-quantifier: 'some'
          filters: |
            coverage:
            tier:
  coverage-gate:
    if: ${{ (github.event_name == 'pull_request' && contains(fromJSON(inputs.plan_jobs || '[]'), 'coverage-gate') && (needs.changes.outputs.coverage == 'true' || contains(fromJSON(inputs.plan_gates || '[]'), 'replay-coverage-gate'))) || (github.event_name == 'push' && needs.changes.outputs.coverage == 'true') || (github.event_name == 'workflow_dispatch' && (inputs.task == 'all' || inputs.task == 'coverage')) }}
    name: coverage-gate (blocking)
    needs: [changes]
    runs-on: ubuntu-24.04
    timeout-minutes: 15
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0
        with:
          go-version-file: go/go.mod
          cache-dependency-path: go/go.sum
          cache: false
      - name: Pre-warm Go modules
        run: scripts/ci/go-mod-download-retry.sh
      - name: Install ripgrep
        run: scripts/ci/install-apt-packages.sh ripgrep
        env:
          GH_TOKEN: ${{ github.token }}
      - name: Run replay coverage gate (blocking)
        env:
          RCOV_REPORT_OUT: specs/generated/replay-coverage-report.json
        run: bash scripts/verify/replay-coverage-gate.sh --blocking
      - name: Fail on committed replay artifact drift
        if: ${{ !cancelled() }}
        run: git diff --exit-code -- specs/generated/replay-coverage-report.json docs/public/reference/generated/replay-coverage.md
      - name: Upload coverage report
        if: ${{ always() }}
        uses: ./.github/actions/retry-upload-artifact
        with:
          name: replay-coverage-report
          path: specs/generated/replay-coverage-report.json
          if-no-files-found: error
  replay-tier:
    if: ${{ (github.event_name == 'pull_request' && contains(fromJSON(inputs.plan_jobs || '[]'), 'replay-tier') && (needs.changes.outputs.tier == 'true' || contains(fromJSON(inputs.plan_gates || '[]'), 'replay-tier'))) || (github.event_name == 'push' && needs.changes.outputs.tier == 'true') || (github.event_name == 'workflow_dispatch' && (inputs.task == 'all' || inputs.task == 'tier')) }}
    name: Offline replay tier vs real Neo4j
    needs: [changes]
    runs-on: ubuntu-24.04
    timeout-minutes: 15
    steps:
      - name: Check out code
        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - name: Set up Go
        uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0
        with:
          go-version-file: go/go.mod
          cache-dependency-path: go/go.sum
          cache: false
      - name: Install contract dependencies
        run: scripts/ci/install-apt-packages.sh ripgrep
        env:
          GH_TOKEN: ${{ github.token }}
      - name: Pre-warm Go modules
        run: scripts/ci/go-mod-download-retry.sh
      - name: Verify replay tier contract
        run: bash scripts/tests/test-verify-replay-tier.sh
      - name: Run offline replay tier against real Neo4j
        run: bash scripts/verify/replay-tier.sh
""".strip("\n").splitlines()

REGISTRY_GATE_CONTROL_LINES = """
  - id: replay-tier
    name: Replay tier (offline cassette replay)
    category: exactness
    layer: replay
    purpose: "Replays recorded ingest/projector cassettes offline and checks the results match the real Neo4j backend."
    tier: ci-heavy
    blocking: true
    triggers:
    local:
      command: "bash scripts/verify/replay-tier.sh"
      test_command: "bash scripts/tests/test-verify-replay-tier.sh"
    ci:
      workflow: replay.yml
      job: "Offline replay tier vs real Neo4j"
    requirements:
      - go
      - docker
    ci_only_reason: ""
""".strip("\n").splitlines()
