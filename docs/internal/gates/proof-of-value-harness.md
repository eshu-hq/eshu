# Proof-of-Value Harness

The proof-of-value harness answers one question with measured numbers: **does an
agent answer better with Eshu than without it?** It was added for issue #3497,
which noted that Eshu had no harness demonstrating end-to-end answer-quality
lift.

## What it compares

The harness runs a representative IaC-reachability task set over a known fixture
corpus and scores two strategies against curated ground truth:

- **baseline_grep** — a faithful "agent with only text search" strategy. It
  calls an artifact `used` when its name appears elsewhere in the corpus and
  `unused` otherwise. It has no graph and no notion of a dynamic/ambiguous
  reference, exactly like an agent restricted to `grep`.
- **eshu** — the real `internal/contract/iac/reachability` analyzer over the same files.

Both verdicts are computed at run time from real tool output. Ground truth comes
from the curated fixture truth file, never from the tool under measurement, so
the reported delta cannot be fabricated.

## Corpus and ground truth

- Corpus: `tests/fixtures/product_truth/dead_iac` — a synthetic, public-safe
  multi-repository corpus covering Terraform, Helm, Kustomize, Ansible, and
  Docker Compose, with used, unused, and dynamic (ambiguous) artifacts.
- Ground truth: `tests/fixtures/product_truth/expected/dead_iac.json` — 18
  per-artifact assertions of expected reachability.

## How to run (historical)

The standalone proof-of-value CLI (cmd/proof-of-value) and package
(internal/proofofvalue) have been retired; the recorded measurement artifact
remains checked in at
`docs/internal/gates/proofofvalue-evidence/issue-3497-dead-iac-v1.json`.

## How to read the scorecard

- `accuracy` — fraction of questions answered with the correct label.
- `dead_prec` / `d_rec` — precision and recall of the `unused` (cleanup
  candidate) decision. Low recall means real dead artifacts were missed; a
  non-zero `dead_fp` means a live artifact was wrongly flagged for deletion.
- `delta` — `eshu - baseline`; positive means Eshu did better.
- `dangerous mistakes avoided` — live artifacts grep would flag for deletion
  that Eshu does not.

## Measured result

Run over the 18-artifact dead-IaC corpus
(`docs/internal/gates/proofofvalue-evidence/issue-3497-dead-iac-v1.json`):

| Strategy | Accuracy | Correct | Dead recall | Dead false positives |
| --- | --- | --- | --- | --- |
| baseline_grep | 0.556 | 10/18 | 0.400 | 0 |
| eshu | 1.000 | 18/18 | 1.000 | 0 |

Delta (eshu − baseline): **+0.444 accuracy**, **+0.600 dead recall**.

The eight baseline failures are explainable, not stacked: grep mislabels all
five dynamic-reference artifacts (`dynamic-target`, `dynamic_role`) as `used`
because the literal name appears inside a templated or interpolated path, and it
misses three unused artifacts. The two `orphan-cache` artifacts (a Terraform
module and a Compose service that share the name) each appear in the other's
files, so grep sees the token elsewhere and wrongly calls them `used` — a real
cross-artifact name collision a text search cannot disambiguate. `orphan_maintenance`
is named in an unreached playbook. Grep still gets the easy cases right —
including two artifacts (`orphan-worker`, `orphan-api`) it correctly calls
unused — so the baseline is faithful, not a strawman.

Note: the baseline excludes each artifact's own definition from its reference
search. For Compose services, whose analyzer artifact path is synthetic, the
declaring `compose.yaml` is excluded explicitly so a service's own YAML key is
never counted as a self-reference (regression-tested in the retired
internal/proofofvalue package). The remaining `orphan-cache` "used" verdict is the
genuine Terraform/Compose name collision above, not a self-reference.

## Honesty boundary

The harness reports misses, not just hits. The scorer has no bias toward Eshu;
if Eshu answered worse, the delta would go negative (covered by the retired
internal/proofofvalue tests). The historical package test
TestHarnessProvesEshuOutperformsBaselineOnRealCorpus ran the full comparison
over the real corpus and failed if the delta was not positive.

## Performance and observability

The harness was an offline scoring and aggregation tool. It ran over a small
static fixture corpus and touched no runtime hot path: there
was no Cypher, no graph write, no queue, no worker, no lease, and no batching in
the retired internal/proofofvalue or cmd/proof-of-value packages. The Eshu strategy reused the
`internal/contract/iac/reachability` analyzer (via the now-retired `Analyze` wrapper over `AnalyzeContext`).

## Extending

The historical harness covered IaC reachability against curated fixture truth
files (for example `tests/fixtures/product_truth/expected/graph_analysis.json`).
