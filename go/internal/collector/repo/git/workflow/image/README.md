# image

## Purpose

`go/internal/collector/repo/git/workflow/image` owns container image evidence from CI workflow files.

## Where this fits

```
sync -> discover -> parse -> emit facts -> enqueue -> reducer -> projection -> query
                                    ^
                              this package
```

`git` drives the repository snapshot and the fact stream. It calls into this
package during emission; this package never calls back into `git`. Anything
both sides need lives in `go/internal/collector/repo/git/model`.

## Exported surface

- `CurrentWorkflowImageFileMetas` — workflow files worth reading this run;
  `CurrentWorkflowImageFileMetasWithReadFailures` also counts the files whose
  digest could not be read, so the git snapshot can mark itself degraded
  (#7978 review F7-1). `CurrentWorkflowImageFileMetasFromDirWithReadFailures`
  scans only `.github/workflows` on warm fenced delta fast paths with the same
  path rules, symlink admission, ignore filters, and read-cap checks. A
  workflow whose discovered size is over `shared.SourceReadCap` is left out
  without a read failure, as a full snapshot leaves it out, and the digest read
  is capped (#8986).
- `EmitWorkflowImageEvidenceFactsForContentFile` — emission through the shared
  writer. It emits image rows and, on the same `ci.workflow_image_evidence`
  kind, Lambda deploy-target rows from
  `workflowimage.ExtractGitHubActionsDeployTargets` (#12978). Deploy-target
  rows use the disjoint `evidence_class` values `workflow_deploy_target` /
  `workflow_deploy_target_unresolved` and `command_kind =
  aws_lambda_update_function_code`, never set `image_ref`, and add the
  optional payload keys `deploy_target_kind`, `deploy_target_name`,
  `deploy_target_account_id`, `deploy_target_region`, and `line_number` (the
  payload schema allows additional properties). Image-identity consumers join
  only `evidence_class = workflow_image_ref`, so they never read these rows.

## Notes

Only `.github/workflows` paths qualify. Widening that predicate changes which
files produce evidence facts and therefore the B-12 snapshot; re-run the
golden-corpus gate if you touch it.

## Verification

```bash
cd go && go test ./internal/collector/repo/git/... -count=1
```

Changes to emitted facts also need the golden-corpus gate (B-7) and the B-12
snapshot; see `docs/public/reference/local-testing/golden-corpus-gate.md`.
