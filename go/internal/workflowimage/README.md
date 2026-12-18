# internal/workflowimage

`workflowimage` extracts public-safe container image evidence from repository
workflow definitions. It is a leaf helper used by collector and query code so
static GitHub Actions workflow command parsing stays consistent across durable
facts and readback summaries.

The package classifies explicit Docker build, buildx, tag, and push commands
into exact, unresolved, or ambiguous evidence. Exact evidence carries a
normalized image reference and command metadata such as workflow path, job,
step, and command kind. It never returns raw shell commands.

`ExtractGitHubActionsDeployTargets` classifies `aws lambda update-function-code`
commands in GitHub Actions `run:` steps into Lambda deploy-target evidence
(#12978). `--function-name <value>` and `--function-name=<value>` resolve
`$NAME`, `${NAME}`, `"$NAME"`, and `${{ env.NAME }}` only against static
literal workflow/job/step `env:` bindings, with inner scopes shadowing outer
ones. A `${{ ... }}` expression other than `env.NAME`, command or backtick
substitution, `${NAME:-x}`-style operators, a single-quoted `'$NAME'`, an
unbound or opaque (`env: ${{ ... }}`) scope, a script-local reassignment, or a
`$GITHUB_ENV` write in an earlier step leaves the target unresolved
(`workflow_deploy_target_unresolved` with a reason) so no false deploy edge can
be derived. Resolved rows (`workflow_deploy_target`) carry the function name,
the account and region when the value is a full or partial ARN or a static
`--region` literal, and the workflow path, job, step, and `run:` line. Raw shell
text is never returned.

Collectors decide how to emit facts from these rows. Reducers decide whether
the evidence can contribute to canonical image identity, and only after registry
facts prove digest or tag identity.
