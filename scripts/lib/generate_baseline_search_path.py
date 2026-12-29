"""Search-path convergence for v1 baseline function definitions.

pg_dump bakes the source database's literal
``SET search_path TO '$user', 'public'`` into SECURITY DEFINER
functions. The pre-squash migrations instead converged each schema
with ``ALTER FUNCTION ... SET search_path FROM CURRENT``, so
isolated-schema boots resolve the function's own schema while
production (public) keeps the pinned posture.
"""

import re


def converge_search_path(out, code):
    """Strip a literal public-pinned SET search_path from a CREATE
    FUNCTION statement and re-emit the FROM CURRENT convergence.

    ``code`` is the comment/string-blanked twin of ``out`` (same
    length), used to locate the signature without matching prose.
    """
    m = re.search(
        r"\s*SET\s+search_path\s+TO\s+(?:'[^']*'\s*,\s*)*'[^']*'\s*",
        out,
        flags=re.I,
    )
    if not m:
        return out
    sig = re.search(
        r"CREATE\s+OR\s+REPLACE\s+FUNCTION\s+([\w\".]+)\s*\(",
        code,
        flags=re.I,
    )
    if not sig:
        return out
    # Balanced scan for the argument list (types may nest).
    open_paren = code.index("(", sig.start())
    depth, close_paren = 0, len(code)
    for i in range(open_paren, len(code)):
        if code[i] == "(":
            depth += 1
        elif code[i] == ")":
            depth -= 1
            if depth == 0:
                close_paren = i
                break
    argtypes = code[open_paren + 1 : close_paren].strip()
    name = sig.group(1)
    out = out[: m.start()] + "\n    " + out[m.end() :]
    return (
        out.rstrip()
        + f"\nALTER FUNCTION {name}({argtypes}) SET search_path FROM CURRENT;\n"
    )


# pg_dump --no-privileges strips the REVOKE ALL ... FROM PUBLIC statements
# the pre-squash migrations issued after creating these objects, and the
# dump-time default grants EXECUTE on every function to PUBLIC. Re-emit
# the revokes for every revoked pre-squash object that still exists in
# the v1 catalog (supply_chain_impact_finding_supports_mark_dirty is
# absent: migration 545 dropped it, so it stays out).
REVOKE_BLOCK = """-- Revoke PUBLIC privileges stripped by pg_dump --no-privileges: the
-- pre-squash migrations revoked PUBLIC access on these SECURITY
-- DEFINER trigger functions (and the two authority tables) after
-- creation; the dump-time default would otherwise grant EXECUTE on
-- every function to PUBLIC.
REVOKE ALL ON FUNCTION advisory_catalog_capture_generation_change() FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_capture_scope_change() FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_generation_has_facts(TEXT, TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_scope_has_rollup_keys(TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION changed_since_cleanup_deleted_scopes() FROM PUBLIC;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_delete() FROM PUBLIC;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_insert() FROM PUBLIC;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_update() FROM PUBLIC;
REVOKE ALL ON FUNCTION generation_retention_row_count_cache_cleanup() FROM PUBLIC;
REVOKE ALL ON FUNCTION supply_chain_impact_winners_capture_activation() FROM PUBLIC;
REVOKE ALL ON FUNCTION supply_chain_impact_winners_capture_scope_delete() FROM PUBLIC;
REVOKE ALL ON owned_target_slot_progress FROM PUBLIC;
REVOKE ALL ON scanner_image_discovery_cursors FROM PUBLIC;
"""
