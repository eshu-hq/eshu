// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main implements the public documentation CLI and environment reference verifier.
// It applies a precision-first contract to concrete references in conservative
// shell fences and leaves excluded shell forms outside the gate's scope. A
// command segment is in scope when it begins with `eshu`, optionally after a
// console prompt, `NAME=value` environment assignments, or `sudo`; those
// prefixes are stripped to find the command, never to rename it. A
// logical line that is a simple list -- segments separated by an unquoted pipe,
// AND, or semicolon -- is split so each segment is checked against its own
// command; every other shell form keeps the whole line out of scope rather than
// risk attributing one command's flags to another. An unquoted subshell or
// command substitution excludes the line whether or not it is a list, because
// its inner words are not arguments of the outer command. Every run reports how many
// command segments it attributed and how many Eshu command lines it skipped
// that way, and asserts both: the skipped population is pinned exactly in each
// direction and the attributed population has a floor, so a scanner whose
// coverage collapsed cannot report a clean run. When -internal-docs-root is
// set, docs/internal CLI command and flag references are verified strictly
// against the live CLI with zero baseline debt (internal test-harness and
// live-smoke ESHU_* variables stay out of production envregistry scope). If
// the baseline or frozen ceiling is malformed, the verifier fails closed. The
// mutable baseline may shrink only within that frozen initial-debt ceiling.
package main
