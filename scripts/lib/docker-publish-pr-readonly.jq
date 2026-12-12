# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Read-only build-step check for .github/workflows/docker-publish-pr.yml,
# used by scripts/test-verify-docker-publish-pr-platforms.sh. Input: the
# workflow's exploded .jobs object (jq -s, so the program reads .[]).
# Output: one line per violation; empty output means every PR job stays
# build-only and read-only. Kept in its own file for the 512-byte heredoc
# budget (go/cmd/heredoc-budget).
  def action: (.uses // "") | tostring | (split("@")[0] // "") | ascii_downcase;
  def inputs($name): [(.with // {}) | to_entries[] | select(.key | ascii_downcase == $name) | .value];
  [ .[] | to_entries[] ] as $jobs
  | [ $jobs[] | .key as $job | (.value.steps // [])[] | . + {job: $job} ] as $steps
  | [ $steps[] | select(action == "docker/build-push-action") ] as $builds
  | (if ($builds | length) < 3 then "expected at least 3 docker/build-push-action steps in PR workflow" else empty end),
    ($jobs[]
      | .key as $job
      | (if (.value.container | type == "object" and has("credentials"))
         then "\($job): container.credentials is forbidden in PR workflow" else empty end),
        ((.value.services // {}) | to_entries[]
         | select(.value | type == "object" and has("credentials"))
         | "\($job) / service \(.key): credentials is forbidden in PR workflow")),
    ($builds[]
      | "\(.job) / \(.name // .uses)" as $at
      | (if inputs("push") != [false]
         then "\($at): PR build push input must be false" else empty end),
        (if inputs("outputs") != []
         then "\($at): PR build outputs input can push" else empty end),
        (if inputs("cache-to") != []
         then "\($at): PR build must not export cache-to" else empty end),
        (if inputs("platforms") != ["${{ env.IMAGE_PLATFORMS }}"]
         then "\($at): PR build must use IMAGE_PLATFORMS" else empty end),
        (["secrets", "secret-files", "secret-envs", "ssh"][] as $k
         | if inputs($k) != [] then "\($at): PR build must not pass \($k)" else empty end)),
    ($steps[]
      | "\(.job) / \(.name // .uses // .run)" as $at
      | (if .uses != null and (action | IN("actions/checkout", "actions/setup-node",
            "docker/setup-buildx-action", "docker/metadata-action",
            "docker/build-push-action") | not)
         then "\($at): action \(action) is not allowlisted in PR workflow" else empty end),
        (if ((.run // "") | gsub("\\\\\n"; " ") | test(
            "docker\\s+([a-z-]+\\s+)?(push|login)\\b|(^|\\s)--push\\b|imagetools\\s+create"
            + "|(--output|--cache-to|\\s-o)(\\s+|=)\\S*(type=registry|push=true)"
            + "|(crane|CRANE_BIN)[\"}]*\\s+(push|copy|cp|tag)\\b"
            + "|cosign\\s+(sign|attest|attach|upload|copy)|oras\\s+(push|attach|cp|copy|tag)\\b"))
         then "\($at): push or sign command is forbidden in PR workflow" else empty end))
