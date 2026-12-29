# orders

## Purpose

Let the owner authorize one agent push without a review receipt, with
one-spend enforcement on the CLI and prompt-hook paths and an auditable log of
every spent token.

## Ownership boundary

| Owns | Does not own |
|---|---|
| Token format v1, validation, atomic spend | Minting `kind=prompt` tokens (the eshu-agent-kit prompt hook) |
| The `push it` line grammar (`Line`) in Go | The ref rules and the order in which checkers run (`attestation.PrePush`) |
| The terminal mint (`MintTerminal`) and its refusal of agent callers | The `ci-gates review-attest owner-order` flags (`go/tools/internal/devcmd/ci-gates`) |

## Layout

| File | Contents |
|---|---|
| `token.go` | `Token`, `Line` and its grammar, `Dir`, validation |
| `consume.go` | `Checker`, binding rules, the atomic claim, the refusal help text |
| `path.go`, `read_unix.go`, `read_other.go` | symlink-free paths and reads |
| `mint.go` | `MintTerminal`, `MintOptions`, `ErrMintByAgent` |
| `testdata/owner-order-grammar.tsv` | the grammar table shared with the kit |

## Grammar

The grammar is ASCII only and matches the kit's mint line for line. Leading
whitespace is exactly space, tab, vertical tab and form feed; case folds only
A-Z. A line mints when it begins with `push it`, the next byte is not an ASCII
letter, digit or underscore, and it holds none of `don't`, `don’t`, `dont`,
`do not`, `not yet`, `wait` or `?`. A prompt holding a `<teammate-message`,
`<cross-session-message`, `<task-notification` or `<system-reminder` wrapper
mints nothing. `testdata/owner-order-grammar.tsv` (`line<TAB>yes|no`) is the
table both repositories run: every `yes` row must be accepted here, so the
consumer is never stricter than the mint.

## Consuming

| Kind | Bound to | Spent by a push whose |
|---|---|---|
| `prompt` | harness pid and start time | ancestry holds that pid with the same start time and no other harness above it |
| `terminal` | branch and worktree hash | branch and worktree match |

A push that later fails at the remote still used its token. A copy of a spent
token is ignored.

## Dependencies

`attestation` for `GitRepo`, `Ancestor`, `ProcessTable` and the request and
verdict types. The tests use `attestation/testrepo`.

## Operator signals

`attestation.PrePush` logs every `lane=owner-order` pass to `push-log.jsonl`
with `token_id`, `token_kind`, and `reason` (alongside every `class=human`
push) and prints a line naming the order, so the owner can audit both `human`
pushes and `owner-order` spends against actual owner authorizations. A refusal
prints the `push it` phrase and the exact terminal command.

## Known limits

- `MintTerminal` refuses agent callers on the CLI path, and tokens are
  one-spend via atomic rename into `owner-orders/used/`.
- `NOT_COVERED` (same-UID local trust boundary): because token files are plain
  JSON in `<git-common-dir>/eshu-review/owner-orders/` (writable by the same
  local UID as the agent), a process with git-dir write access can create a
  token file directly without calling `MintTerminal` or the kit prompt hook —
  the same local trust boundary as a self-captured receipt or `git update-ref`.
  `push-log.jsonl` records every `lane=owner-order` pass (with `token_id`,
  `token_kind`, and `reason`) alongside every `class=human` push so the owner
  can audit spends against actual authorizations, and CI remains the
  non-bypassable gate.

## Change guidance

- Keep the key order of `Token` (it is the on-disk order) and the schema string.
- Never use a Unicode-aware helper in the grammar; the table test guards it.
- A new refusal reason needs a case in `consume_test.go`.
