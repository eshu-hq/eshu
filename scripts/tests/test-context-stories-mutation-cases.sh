#!/usr/bin/env bash
# shellcheck shell=bash
# Companion cases for scripts/tests/test-context-stories-doc-split.sh: the seeded
# mutation cells that prove verify_layout rejects each failure mode (oversize
# pages, missing nav entries, broken fragments, duplicated routes, emptied
# bodies, dropped stubs). Sourced by the mirror after it verifies the real
# tree, which owns verify_layout, seed_mutation_repo,
# expect_mutation_failure, fail, tmp_root and repo_root; split out to keep
# the mirror at or under the 500-line cap.
# shellcheck disable=SC2154  # the mirror defines the layout and seed helpers.
mutation_root="$(seed_mutation_repo oversize)"
awk 'BEGIN { for (i = 1; i <= 451; i++) print "extra line" }' \
  >>"${mutation_root}/docs/public/reference/http-api/context-and-stories.md"
expect_mutation_failure "oversized page is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo missing-nav)"
sed -i.bak '/Story Routes: reference\/http-api\/story-routes.md/d' \
  "${mutation_root}/docs/mkdocs.yml"
expect_mutation_failure "missing navigation entry is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo missing-anchor)"
sed -i.bak '/^## Stories$/d' \
  "${mutation_root}/docs/public/reference/http-api/context-and-stories.md"
expect_mutation_failure "missing legacy heading stub is rejected" "$mutation_root"

# #6065 shipped this fragment with a double hyphen and every gate passed: the
# stub loop checked the destination file only, and `mkdocs build --strict`
# reports a dangling anchor as INFO with exit 0. Flip it back and require a
# failure, so the same broken link cannot return unnoticed.
mutation_root="$(seed_mutation_repo broken-fragment)"
sed -i.bak 's|ask.md#answer-narration-status-seam-hot-path|ask.md#answer-narration-status-seam--hot-path|' \
  "${mutation_root}/docs/public/reference/http-api.md"
expect_mutation_failure "hub fragment that matches no heading is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo duplicate-route)"
printf '%s\n' 'POST /api/v0/impact/trace-deployment-chain' \
  >>"${mutation_root}/docs/public/reference/http-api/story-routes.md"
expect_mutation_failure "route duplicated into the wrong owner is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo duplicated-shared-contract)"
printf '%s\n' '### Evidence boundaries' \
  >>"${mutation_root}/docs/public/reference/http-api/story-routes.md"
expect_mutation_failure "shared contract duplicated into a child is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo missing-shared-link)"
sed -i.bak 's/(context-and-stories.md#shared-response-contract)/(context-and-stories.md)/' \
  "${mutation_root}/docs/public/reference/http-api/story-routes.md"
expect_mutation_failure "child missing the canonical shared-contract link is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo oversize-hub)"
awk 'BEGIN { for (i = 1; i <= 451; i++) print "extra line" }' \
  >>"${mutation_root}/docs/public/reference/http-api.md"
expect_mutation_failure "oversized http-api.md hub is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo hub-section-regrown)"
printf '%s\n' '## Cloud Inventory Readback' \
  >>"${mutation_root}/docs/public/reference/http-api.md"
expect_mutation_failure "section moved back into the hub is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo missing-ask-nav)"
sed -i.bak '/Ask Eshu: reference\/http-api\/ask.md/d' \
  "${mutation_root}/docs/mkdocs.yml"
expect_mutation_failure "missing Ask Eshu navigation entry is rejected" "$mutation_root"

# A heading, nav entry, hub link, and line cap all still pass on an emptied
# page. Keep one mutation per moved page so a body deletion cannot pass.
for emptied in dashboard-sessions ask cloud-inventory; do
  mutation_root="$(seed_mutation_repo "emptied-${emptied}")"
  target="${mutation_root}/docs/public/reference/http-api/${emptied}.md"
  head -1 "$target" >"${target}.head"
  mv "${target}.head" "$target"
  expect_mutation_failure "emptied ${emptied}.md body is rejected" "$mutation_root"
done

mutation_root="$(seed_mutation_repo dropped-hub-stub)"
sed -i.bak '/^## Cloud Resource Graph Paging$/,+3d' \
  "${mutation_root}/docs/public/reference/http-api.md"
expect_mutation_failure "dropped hub anchor stub is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo unlinked-hub-stub)"
sed -i.bak 's|\[cloud resource graph paging\](http-api/cloud-inventory.md#cloud-resource-graph-paging)|cloud resource graph paging|' \
  "${mutation_root}/docs/public/reference/http-api.md"
expect_mutation_failure "hub anchor stub with no link to the owning page is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo changed-title)"
sed -i.bak 's/^# HTTP Story Routes$/# HTTP Story Route Reference/' \
  "${mutation_root}/docs/public/reference/http-api/story-routes.md"
expect_mutation_failure "changed child title is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo hidden-title)"
sed -i.bak 's/^# HTTP Story Routes$/<!-- # HTTP Story Routes -->/' \
  "${mutation_root}/docs/public/reference/http-api/story-routes.md"
expect_mutation_failure "comment-hidden child title is rejected" "$mutation_root"

mutation_root="$(seed_mutation_repo commented-nav)"
sed -i.bak 's/^      - Story Routes:/      # - Story Routes:/' \
  "${mutation_root}/docs/mkdocs.yml"
expect_mutation_failure "commented navigation entry is rejected" "$mutation_root"
