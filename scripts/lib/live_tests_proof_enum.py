"""Hold every *_proof_test.go to exactly one classification (#12585).

Arbiter ruling RE:12585-arb-design, recorded on #12585, made this a
closed-world enumeration, the way *_live_test.go files are already handled.
Every tracked path ending in _proof_test.go is in exactly one of:

  * a ledger row, which makes the file a live proof with a class and owner, or
  * the non_dsn_proofs list in specs/live-tests.v1.yaml, with a non-blank
    reason that says why the file needs no backend.

Membership is by file name only. The *_proof_test.go suffix is matched without
regard to case, since Go compiles zz_Proof_test.go as a test. A path with a
testdata segment is outside the set: Go never builds it, so it needs neither a
row nor an entry. The listing is repo-wide (LS_FILES_ARGS), not only go/,
and NUL-separated, so a path with a space or a non-ASCII byte is listed whole.
A proof under vendor/ or a directory whose name starts with `_` or `.` still
needs a classification even though `go test ./...` skips it: that fails
closed. A path with a space cannot be written as a ledger row or an entry, so
such a proof file can only be renamed.

Nothing here decides whether a proof needs a backend: the file's author does,
and a reviewer checks the reason. The DSN
detector in live_tests_proof_dsn.py runs only as a cross-check: an entry it
flags as gated on a DSN fails. That detector has known limits, so a false
declaration can still pass here; non_dsn_proof_events.py closes the skip and
missing-event cases at run time from Go test events (#12600).
"""

import os
import re
import subprocess

from live_tests_proof_dsn import dsn_gated_proofs
from live_tests_registry import load_non_dsn_proofs

PROOF_SUFFIX = "_proof_test.go"
# The verifier lists files with these git ls-files arguments; the test mirror
# reuses them so both see the same repo-wide set (`*.go` crosses directories).
# -z keeps a path with a space or a non-ASCII byte whole and unquoted.
LS_FILES_ARGS = ("-z", "--others", "--exclude-standard", "--cached", "go/", "*.go")
# YAML reads these plain scalars as null, which is no reason at all.
_NULL_REASONS = frozenset({"~", "null", "Null", "NULL"})
_QUOTED_REASON = re.compile(r"""(?:"((?:[^"\\]|\\.)*)"|'((?:[^']|'')*)')(?:\s+#.*)?""")


def list_repo_files(repo_root: str) -> list[str]:
    """Return the tracked and untracked, non-ignored paths the verifier checks.

    The listing is NUL-separated, so a path is never split on whitespace or
    returned in git's quoted form. Bytes that are not UTF-8 survive through
    surrogateescape, so os.path calls still reach the file.
    """
    out = subprocess.run(["git", "-C", repo_root, "ls-files", *LS_FILES_ARGS],
                         capture_output=True, check=True).stdout
    return [path for path in out.decode("utf-8", "surrogateescape").split("\0") if path]


def is_proof_path(path: str) -> bool:
    """Return whether path is a proof file the enumeration covers.

    The suffix match ignores case because Go compiles zz_Proof_test.go as a
    test, and paths under a testdata directory are skipped because Go never
    builds them.
    """
    return path.lower().endswith(PROOF_SUFFIX) and "/testdata/" not in "/" + path


def _reason_text(path: str, reason: str) -> str:
    """Return the text a YAML reason scalar holds, failing on a malformed one.

    A quoted reason may carry a trailing comment; the quotes must close. An
    unquoted reason may not contain ` #`, the YAML comment trap (#7425), and
    a YAML null such as `~` is no reason.
    """
    value = reason.strip()
    if value[:1] in ("'", '"'):
        quoted = _QUOTED_REASON.fullmatch(value)
        if quoted is None:
            raise ValueError(f"malformed quoted non_dsn_proofs reason for {path}")
        return quoted.group(1) if quoted.group(1) is not None else quoted.group(2)
    if value.startswith("#") or re.search(r"\s#", value):
        raise ValueError(f"unquoted '#' in non_dsn_proofs reason for {path}: quote the full reason")
    return "" if value in _NULL_REASONS else value


def _declared(text: str) -> dict[str, str]:
    """Return the non_dsn_proofs entries, failing on a malformed one."""
    declared: dict[str, str] = {}
    for path, reason in load_non_dsn_proofs(text):
        if not is_proof_path(path):
            raise ValueError(f"non_dsn_proofs entry is not a *{PROOF_SUFFIX} file: {path}")
        if path in declared:
            raise ValueError(f"duplicate non_dsn_proofs entry: {path}")
        if not reason.strip() or not _reason_text(path, reason).strip():
            raise ValueError(f"blank non_dsn_proofs reason for {path}")
        declared[path] = reason
    return declared


def partition_proofs(
    text: str, repo_root: str, tracked: list[str], classes: dict[str, str]
) -> tuple[set[str], set[str]]:
    """Check the proof-file partition without the DSN cross-check.

    Args:
      text: Flat ledger text from live_tests_registry.load_ledger_text.
      repo_root: Repository checkout the tracked paths are relative to.
      tracked: The verifier's tracked and untracked, non-ignored paths.
      classes: Ledger row class by file path.

    Returns:
      The tracked *_proof_test.go files that have a ledger row, and the
      declared non_dsn_proofs paths for cross_check_dsn.

    Raises:
      ValueError: A proof file is in neither place or in both, an entry is
        malformed or names a missing file, or a retired row names a proof
        file.
    """
    declared = _declared(text)
    present = set(tracked)
    for path in declared:
        if path not in present or not os.path.isfile(os.path.join(repo_root, path)):
            raise ValueError(f"non_dsn_proofs entry names missing file: {path}")
        if path in classes:
            raise ValueError(f"proof test has both a ledger row and a non_dsn_proofs entry: {path}")
    retired = sorted(p for p, cls in classes.items() if cls == "retired" and is_proof_path(p))
    if retired:
        raise ValueError(
            f"retired row names a *{PROOF_SUFFIX} file; a hermetic repair moves it to "
            f"non_dsn_proofs: {retired[0]}")
    proofs = sorted(p for p in present if is_proof_path(p))
    unclassified = [p for p in proofs if p not in classes and p not in declared]
    if unclassified:
        raise ValueError(
            f"{len(unclassified)} unclassified proof test(s): add a ledger row or a "
            f"non_dsn_proofs entry, first: {unclassified[:5]}")
    return {p for p in proofs if p in classes}, set(declared)


def cross_check_dsn(repo_root: str, tracked: list[str], declared: set[str]) -> None:
    """Fail when the DSN detector flags a declared non_dsn_proofs entry.

    This is the slow half of the check: it reads every Go file it can reach
    from a proof, so the verifier runs it after its cheap checks.

    Raises:
      ValueError: A declared entry is gated on a DSN.
    """
    gated = sorted(set(dsn_gated_proofs(repo_root, tracked)) & declared)
    if gated:
        raise ValueError(
            f"{len(gated)} non_dsn_proofs entr(ies) declared non-DSN but gated on a DSN, "
            f"first: {gated[:5]}")


def check_proof_enumeration(
    text: str, repo_root: str, tracked: list[str], classes: dict[str, str]
) -> set[str]:
    """Run partition_proofs then cross_check_dsn; return the proofs with rows.

    Raises:
      ValueError: Either check fails.
    """
    rowed, declared = partition_proofs(text, repo_root, tracked, classes)
    cross_check_dsn(repo_root, tracked, declared)
    return rowed
