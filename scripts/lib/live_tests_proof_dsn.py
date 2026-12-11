"""Find *_proof_test.go files that skip when their DSN is unset (#12585)."""

import os
import re
import sys

DSN_READ = re.compile(r"Getenv\([^)]*DSN")
SKIP_CALL = re.compile(r"\bt\.Skip(?:f|Now)?\(")
DSN_NAME = re.compile(r"ESHU_\w*DSN")


def dsn_gated_proofs(repo_root: str, tracked: list[str]) -> list[str]:
    """Return proof files that read a DSN env var or skip naming one.

    A file qualifies when it reads an env var whose name contains DSN, or
    when it calls t.Skip and names an ESHU_*DSN* variable (the DSN may come
    from a helper in another file). Hermetic proof files stay out.
    """
    found = []
    for path in tracked:
        if not path.endswith("_proof_test.go"):
            continue
        try:
            with open(os.path.join(repo_root, path)) as handle:
                src = handle.read()
        except OSError:
            continue
        if DSN_READ.search(src) or (SKIP_CALL.search(src) and DSN_NAME.search(src)):
            found.append(path)
    return found


def classified_dsn_gated_proofs(repo_root: str, tracked: list[str], rows: set[str]) -> list[str]:
    """Return the DSN-gated proof files, exiting if the ledger lacks a row."""
    found = dsn_gated_proofs(repo_root, tracked)
    missing = [path for path in found if path not in rows]
    if missing:
        sys.exit(f"{len(missing)} unclassified DSN-gated proof test(s), first: {missing[:5]}")
    return found
