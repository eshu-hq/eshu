#!/usr/bin/env bash
#
# cgo-cflags.sh - shared helper that sets the C dialect for optional CGO builds
# (such as localgraph tree-sitter tests).
#
# Why: GCC 15 on glibc 2.43 defaults to C23, where <stdlib.h> defines C23
# _Generic wrappers and stricter prototypes that can break bundled C grammar
# sources on a cold Go build cache. Compiling optional CGO packages as gnu17
# keeps those builds portable across toolchains.
#
# To remove this flag, follow "Removing the flag" in
# docs/internal/testing/cgo-cflags.md. scripts/verify/cgo-cflags-guard.sh keeps
# the set of entrypoints in step until then.
#
# Go's own default for CGO_CFLAGS is "-O2 -g". Setting CGO_CFLAGS replaces that
# default instead of adding to it, so the value starts from the caller's
# process env, then from `go env CGO_CFLAGS` (which carries a developer's
# `go env -w` value and Go's "-O2 -g" default), then from "-O2 -g" when go is
# not on PATH. Without that, every tree-sitter grammar would compile unoptimized.
# The exported value goes into the process env, which beats the go env file for
# the child go processes, so it carries the developer's flags forward rather
# than dropping them.
#
# Usage (bash 3.2 compatible):
#   source "<repo>/scripts/lib/common/cgo-cflags.sh"
#   eshu_export_cgo_cflags
#   eshu_cgo_cflags            # prints the value without exporting it

# eshu_cgo_cflags prints the CGO_CFLAGS value to use. It appends -std=gnu17 to
# the caller's CGO_CFLAGS (process env first, then `go env CGO_CFLAGS`, then
# Go's "-O2 -g" default) and never clobbers it. A caller that already chose a
# C dialect with any -std= keeps that choice, and the result is idempotent.
eshu_cgo_cflags() {
	local base="${CGO_CFLAGS:-}"
	if [ -z "${base}" ] && command -v go >/dev/null 2>&1; then
		base="$(go env CGO_CFLAGS 2>/dev/null || true)"
	fi
	if [ -z "${base}" ]; then
		base="-O2 -g"
	fi
	case " ${base} " in
	*" -std="*)
		printf '%s' "${base}"
		;;
	*)
		printf '%s -std=gnu17' "${base}"
		;;
	esac
}

# eshu_export_cgo_cflags exports CGO_CFLAGS with eshu_cgo_cflags's value.
eshu_export_cgo_cflags() {
	local value
	value="$(eshu_cgo_cflags)"
	CGO_CFLAGS="${value}"
	export CGO_CFLAGS
}
