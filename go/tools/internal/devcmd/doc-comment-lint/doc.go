// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command doc-comment-lint rejects placeholder doc comments on exported Go
// declarations that a branch adds or changes (#12129).
//
// revive's exported rule (go/.golangci-exported.yml) already fails an exported
// identifier with no doc comment, and a comment that does not start with the
// identifier's name. It accepts "// Foo ..." and "// TODO" above Foo's
// declaration, which tell a reader nothing. This command closes that gap.
//
// A doc comment is a placeholder when it is empty, is only the identifier,
// opens with TODO, FIXME, TBD, XXX or WIP (alone or right after the
// identifier), or holds nothing but filler after the identifier ("Foo ...",
// "Foo is ..."). A real sentence that mentions TODO or an ellipsis passes.
//
// Scope is new and changed code, like the revive run: the command diffs the
// working tree against -base with git diff -U0, treats an untracked Go file as
// wholly added, and checks an exported declaration only when a line of its doc
// comment or its name line was added. Test files, testdata directories and
// generated files are skipped. The diff is read with fixed a/ and b/ prefixes
// and unquoted paths, and untracked files come from git ls-files -z, so spaces,
// non-ASCII bytes and the user's diff.* settings cannot hide a file.
// Exported means a function, a method on an exported type, or a type, const or
// var spec; a group doc comment on a const or var block is checked once.
//
// Exit codes: 0 clean, 1 at least one placeholder, 2 usage or git error.
// scripts/verify/exported-doc-comments.sh runs it beside revive, and
// scripts/tests/test-exported-doc-comments.sh holds the seeded RED/GREEN proof.
package main
