#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Collapse-move regression cases sourced by scripts/tests/test-verify-filename-stutter.sh.

# 36. GREEN via --range: collapse move -- the base subdir is deleted by the
# change, so a file moved up out of it must not flag the removed sibling
# (the projector collapse moved code/function/* up to code/function_*.go
# and removed function/).
repo41="$(new_repo)"
mkdir -p "$repo41/go/internal/projector/code/function"
printf 'package function\n' > "$repo41/go/internal/projector/code/function/intents.go"
export ESHU_STUTTER_REPO_ROOT="$repo41"
git -C "$repo41" add -A && git -C "$repo41" commit -qm base
git -C "$repo41" mv go/internal/projector/code/function/intents.go go/internal/projector/code/function_intents.go
git -C "$repo41" add -A && git -C "$repo41" commit -qm collapse
rc="$(run_gate --range HEAD~1)"
check "--range file moved up from a deleted sibling dir is GREEN" 0 "$rc"

# 37. RED via --range: same first word, but the sibling dir survives the
# change -- the skip covers only siblings the change deleted.
repo42="$(new_repo)"
mkdir -p "$repo42/go/internal/projector/code/function"
printf 'package function\n' > "$repo42/go/internal/projector/code/function/keep.go"
export ESHU_STUTTER_REPO_ROOT="$repo42"
git -C "$repo42" add -A && git -C "$repo42" commit -qm base
printf 'package code\n' > "$repo42/go/internal/projector/code/function_intents.go"
git -C "$repo42" add -A && git -C "$repo42" commit -qm sibling
rc="$(run_gate --range HEAD~1)"
check "--range first-word match with surviving sibling dir is RED" 1 "$rc"

# 38. GREEN via --staged: same collapse shape uncommitted -- the staged
# index no longer lists the base subdir even though HEAD still has it.
repo43="$(new_repo)"
mkdir -p "$repo43/go/internal/projector/code/function"
printf 'package function\n' > "$repo43/go/internal/projector/code/function/intents.go"
export ESHU_STUTTER_REPO_ROOT="$repo43"
git -C "$repo43" add -A && git -C "$repo43" commit -qm base
git -C "$repo43" mv go/internal/projector/code/function/intents.go go/internal/projector/code/function_intents.go
git -C "$repo43" add -A
rc="$(run_gate --staged)"
check "staged file moved up from a deleted sibling dir is GREEN" 0 "$rc"

# 39. GREEN via default mode: uncommitted staged collapse -- default mode
# scans both base...HEAD and --cached, so sib_fill must consult the staged
# index rather than HEAD (which still lists the deleted dir).
rc="$(ESHU_STUTTER_UPSTREAM=HEAD run_gate)"
check "default mode staged file moved up from a deleted sibling dir is GREEN" 0 "$rc"
