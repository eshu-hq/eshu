# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Push-fence check for .github/workflows/docker-publish.yml, used by
# scripts/tests/test-verify-docker-publish-pr-platforms.sh. Input: the workflow's
# exploded .jobs object (jq -s, so the program reads .[]). Output: one line
# per step that could push or sign an image on a pull_request event; no
# output means every such step carries the exact no-PR fence. Kept in its
# own file so the program is not a heredoc over the 512-byte budget
# (go/tools/internal/devcmd/heredoc-budget).
  def action: (.uses // "") | tostring | (split("@")[0] // "") | ascii_downcase;
  def inputs($name): [(.with // {}) | to_entries[] | select(.key | ascii_downcase == $name) | .value];
  def cache_ok: type == "string" and test(
    "^\\$\\{\\{ github\\.event_name == 'push' && ('type=registry,[^']*'|format\\('type=registry,[^']*', matrix\\.component\\)) \\|\\| '' \\}\\}$");
  [ .[] | to_entries[] | .key as $job | (.value.steps // [])[] | . + {job: $job} ] as $steps
  | [ $steps[] | select(action == "docker/build-push-action") ] as $builds
  | (if ($builds | length) == 0 then "no docker/build-push-action step found" else empty end),
    ($builds[]
      | "\(.job) / \(.name // .uses)" as $at
      | (if inputs("push") != ["${{ github.event_name != 'pull_request' }}"] and inputs("push") != [false]
         then "\($at): push input is not the no-PR fence" else empty end),
        (if inputs("outputs") != [] then "\($at): outputs input can push" else empty end),
        (if (inputs("cache-to") | all(cache_ok)) then empty
         else "\($at): cache-to is not limited to push events" end)),
    ($steps[]
      | select(.job | IN("promote-moving-tags", "attach-release-sbom",
          "publish-ci-service-mirrors", "verify-public-ci-service-mirrors") | not)
      | select(.if != "${{ github.event_name != 'pull_request' }}")
      | "\(.job) / \(.name // .uses // .run)" as $at
      | (if .uses != null and (action | IN("actions/checkout", "actions/setup-node",
            "docker/setup-buildx-action", "docker/metadata-action",
            "docker/build-push-action") | not)
         then "\($at): action \(action) without the exact no-PR fence" else empty end),
        (if ((.run // "") | gsub("\\\\\n"; " ") | test(
            "docker\\s+([a-z-]+\\s+)?(push|login)\\b|(^|\\s)--push\\b|imagetools\\s+create"
            + "|(--output|--cache-to|\\s-o)(\\s+|=)\\S*(type=registry|push=true)"
            + "|(crane|CRANE_BIN)[\"}]*\\s+(push|copy|cp|tag)\\b"
            + "|cosign\\s+(sign|attest|attach|upload|copy)|oras\\s+(push|attach|cp|copy|tag)\\b"))
         then "\($at): push or sign command without the exact no-PR fence" else empty end))
