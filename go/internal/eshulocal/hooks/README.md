# localhooks

## Purpose

Stdlib-only git hook manager and MCP client configuration snippet generator for
zero-Docker local SQLite code-graph workflows (`eshu local hooks install` and
`eshu local hooks snippet`).

## Ownership boundary

Owns:

- Idempotent fenced `post-commit` and `post-checkout` hook block installation
  and removal (`InstallHooks`, `UninstallHooksWithOptions`,
  `ResolveGitHooksDir`), preserving user-authored hook content and enforcing
  git common-directory containment (`ErrExternalHooksDir`) unless explicitly
  opted out via `HookOptions.AllowExternalHooksDir`.
- Ready-to-paste client snippets (`ClientSnippet`) for `claude`, `codex`, and
  `antigravity` invoking `eshu local mcp --worktree <root>` (which delegates
  stdio MCP serving to `eshu-mcp --transport stdio --local-sqlite`).

Does not own MCP protocol framing, tool dispatch, or SQLite indexing.

## Dependencies

Go standard library only. Enforced as `CGO_ENABLED=0` pure Go by
`go/internal/storage/localgraph/pure_go_boundary_test.go`.

## Telemetry

None; functions return structured `HookInstallResult` values and typed errors
(`ErrExternalHooksDir`) for CLI rendering.

## Gotchas / invariants

- Strips ambient `GIT_*` environment variables when invoking `git rev-parse`
  so callers running inside git hook subshells resolve the intended worktree.
- Rejects control characters in `HookOptions.Binary` and shell-quotes non-simple
  binary paths before rendering hook blocks.
- Refuses symlinks and `core.hooksPath` values escaping `git --git-common-dir`
  by default.

## Related docs

- `docs/public/run-locally/mcp-local.md`
- `docs/internal/design/eshu-ecosystem-repository-migration.md`
