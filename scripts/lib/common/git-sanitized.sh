#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# git-sanitized.sh — run git with global and system configuration disabled so
# fixture staging and satellite clones produce reproducible commits across
# developer machines and CI runners.

# golden_corpus_git runs one git command with the developer's global and system
# configuration switched off. Inline environment assignments still reach git,
# so commit sites keep their pinned identity.
golden_corpus_git() {
	env -u GIT_CONFIG_COUNT -u GIT_CONFIG_PARAMETERS \
		-u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR \
		-u GIT_OBJECT_DIRECTORY -u GIT_ALTERNATE_OBJECT_DIRECTORIES \
		-u GIT_DEFAULT_HASH -u GIT_TEMPLATE_DIR -u GIT_ATTR_SOURCE \
		-u GIT_NAMESPACE -u GIT_CEILING_DIRECTORIES \
		GIT_CONFIG_GLOBAL=/dev/null \
		GIT_CONFIG_SYSTEM=/dev/null \
		GIT_ATTR_NOSYSTEM=1 \
		git -c core.attributesFile=/dev/null "$@"
}
