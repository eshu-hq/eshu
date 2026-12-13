#!/usr/bin/env bash
# Measures tools/list per surface with the command from epic #8752.
#
# Usage: ESHU_MCP_BASE_URL=https://host ESHU_MCP_KEY=... ./measure_tools_list.sh
# Follows nextCursor to the last page. Prints one line per surface: surface,
# tool count, page count, and the byte size of the compact tools array across
# all pages.
set -euo pipefail
: "${ESHU_MCP_BASE_URL:?set ESHU_MCP_BASE_URL}"
: "${ESHU_MCP_KEY:?set ESHU_MCP_KEY}"
tmp="$(mktemp)"
all="$(mktemp)"
trap 'rm -f "$tmp" "$all"' EXIT
for surface in full router core_router; do
  printf '[]' >"$all"
  cursor=""
  pages=0
  max_pages=100
  seen_cursors="|"
  while :; do
    pages=$((pages + 1))
    if [[ "$pages" -gt "$max_pages" ]]; then
      echo "tools/list exceeded ${max_pages} pages on surface ${surface}" >&2
      exit 1
    fi
    body="$(jq -nc --arg cursor "$cursor" \
      '{jsonrpc:"2.0",id:1,method:"tools/list",params:(if $cursor == "" then {} else {cursor:$cursor} end)}')"
    # The key goes through a curl config on stdin so it never appears in argv.
    printf 'header = "Authorization: Bearer %s"\n' "$ESHU_MCP_KEY" |
      curl -sS -K - -X POST \
        "${ESHU_MCP_BASE_URL%/}/mcp/message?surface=${surface}" \
        -H 'Content-Type: application/json' \
        -d "$body" -o "$tmp"
    jq -e '.result.tools' "$tmp" >/dev/null
    merged="$(jq -c --slurpfile page "$tmp" '. + $page[0].result.tools' "$all")"
    printf '%s' "$merged" >"$all"
    cursor="$(jq -r '.result.nextCursor // ""' "$tmp")"
    [[ -n "$cursor" ]] || break
    if [[ "$seen_cursors" == *"|${cursor}|"* ]]; then
      echo "tools/list repeated cursor on surface ${surface}" >&2
      exit 1
    fi
    seen_cursors="${seen_cursors}${cursor}|"
  done
  count="$(jq 'length' "$all")"
  bytes="$(jq -c '.' "$all" | wc -c | tr -d ' ')"
  printf '%s\t%s tools\t%s pages\t%s bytes\n' "$surface" "$count" "$pages" "$bytes"
done
