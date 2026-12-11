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
row nor an entry. The listing is repo-wide (LS_FILES_ARGS), not only go/.
Nothing here decides whether a proof needs a backend: the file's author does, and a reviewer checks the reason. The DSN
detector in live_tests_proof_dsn.py runs only as a cross-check: an entry it
flags as gated on a DSN fails. That detector has known limits, so a false
declaration can still pass here; #12600 tracks the runtime check that closes
it from Go test events.
"""

import os
import re
import sys

from live_tests_proof_dsn import dsn_gated_proofs
from live_tests_registry import load_non_dsn_proofs

PROOF_SUFFIX = "_proof_test.go"
# The verifier lists files with these git ls-files arguments; the test mirror
# reuses them so both see the same repo-wide set (`*.go` crosses directories).
LS_FILES_ARGS = ("--others", "--exclude-standard", "--cached", "go/", "*.go")


def is_proof_path(path: str) -> bool:
    """Return whether path is a proof file the enumeration covers.

    The suffix match ignores case because Go compiles zz_Proof_test.go as a
    test, and paths under a testdata directory are skipped because Go never
    builds them.
    """
    return path.lower().endswith(PROOF_SUFFIX) and "/testdata/" not in "/" + path


def _unquoted(reason: str) -> str:
    """Return reason without one pair of surrounding YAML quotes."""
    value = reason.strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
        return value[1:-1]
    return value


def _declared(text: str) -> dict[str, str]:
    """Return the non_dsn_proofs entries, failing on a malformed one."""
    declared: dict[str, str] = {}
    for path, reason in load_non_dsn_proofs(text):
        if not is_proof_path(path):
            raise ValueError(f"non_dsn_proofs entry is not a *{PROOF_SUFFIX} file: {path}")
        if path in declared:
            raise ValueError(f"duplicate non_dsn_proofs entry: {path}")
        if not _unquoted(reason).strip():
            raise ValueError(f"blank non_dsn_proofs reason for {path}")
        # Same YAML comment trap as ledger rows (#7425): quote such a reason.
        if not reason.lstrip().startswith(('"', "'")) and (
                reason.lstrip().startswith("#") or re.search(r"\s#", reason)):
            raise ValueError(f"unquoted '#' in non_dsn_proofs reason for {path}: quote the full reason")
        declared[path] = reason
    return declared


def check_proof_enumeration(
    text: str, repo_root: str, tracked: list[str], classes: dict[str, str]
) -> set[str]:
    """Check the proof-file partition and return the proof files with rows.

    Args:
      text: Flat ledger text from live_tests_registry.load_ledger_text.
      repo_root: Repository checkout the tracked paths are relative to.
      tracked: The verifier's tracked and untracked, non-ignored paths.
      classes: Ledger row class by file path.

    Returns:
      The tracked *_proof_test.go files that have a ledger row.

    Raises:
      ValueError: A proof file is in neither place or in both, an entry is
        malformed or names a missing file, a retired row names a proof
        file, or the DSN cross-check flags a declared entry.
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
    gated = sorted(set(dsn_gated_proofs(repo_root, tracked)) & declared.keys())
    if gated:
        raise ValueError(
            f"{len(gated)} non_dsn_proofs entr(ies) declared non-DSN but gated on a DSN, "
            f"first: {gated[:5]}")
    return {p for p in proofs if p in classes}


def enumerated_proofs(
    text: str, repo_root: str, tracked: list[str], classes: dict[str, str]
) -> set[str]:
    """Return check_proof_enumeration's result, exiting with its error."""
    try:
        return check_proof_enumeration(text, repo_root, tracked, classes)
    except ValueError as error:
        sys.exit(str(error))
