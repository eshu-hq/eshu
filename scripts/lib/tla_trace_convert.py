#!/usr/bin/env python3
"""Convert one NDJSON queue trace to a Trace*.tla TraceLog definition.

Invoked by scripts/verify-formal-specs.sh --trace-validate (#12387) as:

    tla_trace_convert.py <module> <trace.ndjson> <out.tla> <src.tla>

Reads the NDJSON trace, validates every record fail-closed against the
module's schema (unknown modules, actions, statuses, missing/extra fields,
and non-contiguous seq values are errors, never coerced; values are
allowlisted before they reach the TLA text), writes a copy of <src.tla>
with its single-line TraceLog definition replaced by the converted
records to <out.tla>, and prints the record count on stdout. Conversion
errors print "verify-formal-specs: trace conversion failed: ..." on
stderr and exit 1.
"""

import json
import sys

SCHEMAS = {
  "TraceReducerLease": {
    "fields": ["spec","seq","action","worker","row","status","tok","accepted"],
    "actions": {"claim","heartbeat","ack","retry","fail","expire","reopen"},
    "env": {"expire","reopen"},
    "enums": {"worker": {"w1","w2","none"}, "row": {"r1","r2"},
              "status": {"pending","retrying","claimed","succeeded","dead_letter"}},
    "ints": ["tok"], "tla": ["action","worker","row","status","tok","accepted"]},
  "TraceProjectorGeneration": {
    "fields": ["spec","seq","action","worker","gen","status","gstatus","attempt","fence","accepted"],
    "actions": {"ingest","claim","heartbeat","ack","retry","fail","expire","reproject","recovery_replay","retention","supersede"},
    "env": {"ingest","expire","reproject","recovery_replay","retention"},
    "enums": {"worker": {"w1","w2","none"}, "gen": {"g1","g2"},
              "status": {"absent","pending","retrying","claimed","succeeded","dead_letter","superseded","deleted"},
              "gstatus": {"absent","pending","active","superseded","failed","deleted"}},
    "ints": ["attempt","fence"], "tla": ["action","worker","gen","status","gstatus","attempt","fence","accepted"]},
}


def fail(msg):
    print(f"verify-formal-specs: trace conversion failed: {msg}", file=sys.stderr)
    sys.exit(1)


def main(argv):
    module, trace_path, out_tla, src_tla = argv[1:5]
    schema = SCHEMAS.get(module) or fail(f"unsupported trace spec {module!r}")
    recs = []
    for lineno, line in enumerate(open(trace_path, encoding="utf-8"), 1):
        if not line.strip():
            continue
        try:
            rec = json.loads(line)
        except json.JSONDecodeError as e:
            fail(f"{trace_path}:{lineno}: invalid JSON: {e}")
        if not isinstance(rec, dict) or sorted(rec) != sorted(schema["fields"]):
            fail(f"{trace_path}:{lineno}: fields must be exactly {schema['fields']}")
        if rec["spec"] != module:
            fail(f"{trace_path}:{lineno}: spec {rec['spec']!r} != {module!r}")
        if not isinstance(rec["seq"], int) or isinstance(rec["seq"], bool):
            fail(f"{trace_path}:{lineno}: seq must be an integer, got {rec['seq']!r}")
        if rec["seq"] != len(recs) + 1:
            fail(f"{trace_path}:{lineno}: seq {rec['seq']!r} != {len(recs)+1}")
        if rec["action"] not in schema["actions"]:
            fail(f"{trace_path}:{lineno}: unknown action {rec['action']!r}")
        for k, allowed in schema["enums"].items():
            if rec[k] not in allowed:
                fail(f"{trace_path}:{lineno}: {k} {rec[k]!r} not in {sorted(allowed)}")
        for k in schema["ints"]:
            if not isinstance(rec[k], int) or isinstance(rec[k], bool) or rec[k] < 0:
                fail(f"{trace_path}:{lineno}: {k} must be a non-negative integer")
        if not isinstance(rec["accepted"], bool):
            fail(f"{trace_path}:{lineno}: accepted must be boolean")
        if rec["action"] in schema["env"] and (rec["worker"] != "none" or not rec["accepted"]):
            fail(f"{trace_path}:{lineno}: environment action {rec['action']!r} must carry worker 'none' and accepted true")
        parts = []
        for k in schema["tla"]:
            v = rec[k]
            parts.append(f'{k} |-> {"TRUE" if v else "FALSE"}' if isinstance(v, bool)
                         else f"{k} |-> {v}" if isinstance(v, int) else f'{k} |-> "{v}"')
        recs.append("[" + ", ".join(parts) + "]")
    if not recs:
        fail(f"{trace_path}: no trace records")
    lines = open(src_tla, encoding="utf-8").read().splitlines()
    out, done = [], False
    for ln in lines:
        if ln.startswith("TraceLog =="):
            out.append("TraceLog == <<" + ", ".join(recs) + ">>")
            done = True
        else:
            out.append(ln)
    if not done:
        fail(f"{src_tla}: no TraceLog line")
    open(out_tla, "w", encoding="utf-8").write("\n".join(out) + "\n")
    print(len(recs))


if __name__ == "__main__":
    main(sys.argv)
