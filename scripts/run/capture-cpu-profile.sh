#!/usr/bin/env bash
# capture-cpu-profile.sh — event-driven CPU profile capture for an `eshu graph
# start` run.
#
# Waits for a log marker that signals "interesting phase begins" in the
# run log, sleeps briefly to let the workers ramp into steady state, then
# captures CPU profiles from the ingester pprof endpoint and, when configured,
# an auxiliary Go service pprof endpoint in parallel. After the CPU window
# closes, it snapshots heap, allocs, and goroutine state on the aux side, and
# a goroutine snapshot on the ingester side.
#
# Usage:
#   capture-cpu-profile.sh <RUN_DIR> <INGESTER_PPROF> [AUX_PPROF|-]
#
#   RUN_DIR         directory containing run.log; profiles/ subdir is created
#                   if missing
#   INGESTER_PPROF  host:port for the ingester's pprof endpoint (e.g.
#                   127.0.0.1:53210 or :0-assigned port discovered from
#                   the run.log "pprof server listening" line)
#   AUX_PPROF       optional host:port for a second Go service pprof endpoint
#                   (any binary with ESHU_PPROF_ADDR set)
#                   pass "-" or omit it for ingester-only parse profiling
#
# Tuning via env vars:
#   PPROF_LOG_MARKER   ripgrep pattern that signals "begin capturing"
#                      (default: 'canonical phase group completed.*phase=files',
#                      which fires when files phase ends and entities phase
#                      begins on the eshu canonical writer)
#   PPROF_SLEEP_S      seconds to sleep between the marker and starting
#                      the CPU profile (default: 5; use larger values if
#                      the workers take longer to reach steady state)
#   PPROF_CPU_S        CPU profile capture window in seconds (default: 20;
#                      the previous default of 60 outlived fast entities
#                      phases)
#   PPROF_MARKER_TIMEOUT_S
#                      maximum seconds to wait for the marker before
#                      giving up (default: 1500 = 25 min)
#
# Outputs (in $RUN_DIR/profiles/):
#   watcher.log              human-readable timestamps for each step
#   ingester-cpu-${PPROF_CPU_S}s.pb.gz
#   ingester-goroutines.txt
#   aux-cpu-${PPROF_CPU_S}s.pb.gz (when AUX_PPROF is provided)
#   aux-heap.pb.gz              (when AUX_PPROF is provided)
#   aux-allocs.pb.gz            (when AUX_PPROF is provided)
#   aux-goroutines.txt          (when AUX_PPROF is provided)
#
# Exit codes:
#   0 — capture completed (profiles may still be empty if the pprof endpoint
#       died mid-curl; check watcher.log byte counts)
#   1 — marker never appeared within PPROF_MARKER_TIMEOUT_S
#   2 — bad argument

set -euo pipefail

if [ "$#" -lt 2 ] || [ "$#" -gt 3 ]; then
  echo "usage: $0 <RUN_DIR> <INGESTER_PPROF> [AUX_PPROF|-]" >&2
  exit 2
fi

RUN_DIR="$1"
INGESTER_PPROF="$2"
AUX_PPROF="${3:-}"
CAPTURE_AUX=1
if [ -z "$AUX_PPROF" ] || [ "$AUX_PPROF" = "-" ]; then
  CAPTURE_AUX=0
fi

PPROF_LOG_MARKER="${PPROF_LOG_MARKER:-canonical phase group completed.*phase=files}"
PPROF_SLEEP_S="${PPROF_SLEEP_S:-5}"
PPROF_CPU_S="${PPROF_CPU_S:-20}"
PPROF_MARKER_TIMEOUT_S="${PPROF_MARKER_TIMEOUT_S:-1500}"

LOG="$RUN_DIR/run.log"
PROFILE_DIR="$RUN_DIR/profiles"
mkdir -p "$PROFILE_DIR"
WATCHER_LOG="$PROFILE_DIR/watcher.log"

ts() { date -u +%FT%TZ; }

{
  if [ "$CAPTURE_AUX" -eq 1 ]; then
    echo "[$(ts)] profile watcher started (ingester + aux)"
  else
    echo "[$(ts)] profile watcher started (ingester only)"
  fi
  echo "[$(ts)]   RUN_DIR=$RUN_DIR"
  echo "[$(ts)]   INGESTER_PPROF=$INGESTER_PPROF AUX_PPROF=${AUX_PPROF:-<disabled>}"
  echo "[$(ts)]   PPROF_LOG_MARKER='$PPROF_LOG_MARKER' PPROF_SLEEP_S=$PPROF_SLEEP_S PPROF_CPU_S=$PPROF_CPU_S"
} > "$WATCHER_LOG"

# Wait for the marker, with a hard timeout so the watcher cannot wedge
# forever if the eshu process dies before reaching the interesting phase.
ELAPSED=0
while [ "$ELAPSED" -lt "$PPROF_MARKER_TIMEOUT_S" ]; do
  if rg -q "$PPROF_LOG_MARKER" "$LOG" 2>/dev/null; then
    break
  fi
  sleep 5
  ELAPSED=$((ELAPSED + 5))
done

if [ "$ELAPSED" -ge "$PPROF_MARKER_TIMEOUT_S" ]; then
  echo "[$(ts)] TIMEOUT waiting for marker after ${PPROF_MARKER_TIMEOUT_S}s; aborting" >> "$WATCHER_LOG"
  exit 1
fi

echo "[$(ts)] marker matched; sleeping ${PPROF_SLEEP_S}s for workers to reach steady state" >> "$WATCHER_LOG"
sleep "$PPROF_SLEEP_S"

if [ "$CAPTURE_AUX" -eq 1 ]; then
  echo "[$(ts)] starting ${PPROF_CPU_S}s CPU profiles (parallel: ingester + aux)" >> "$WATCHER_LOG"
else
  echo "[$(ts)] starting ${PPROF_CPU_S}s CPU profile (ingester only)" >> "$WATCHER_LOG"
fi

INGESTER_CPU="$PROFILE_DIR/ingester-cpu-${PPROF_CPU_S}s.pb.gz"

# curl exits non-zero when the pprof endpoint dies mid-capture (e.g. the
# eshu stack tore down before the seconds= window closed). We want to
# capture that rc in the watcher log rather than abort the script, so
# allow these specific commands to continue on failure under `set -e`.
curl -sS -o "$INGESTER_CPU" "http://${INGESTER_PPROF}/debug/pprof/profile?seconds=${PPROF_CPU_S}" &
ING_PID=$!
if [ "$CAPTURE_AUX" -eq 1 ]; then
  AUX_CPU="$PROFILE_DIR/aux-cpu-${PPROF_CPU_S}s.pb.gz"
  curl -sS -o "$AUX_CPU" "http://${AUX_PPROF}/debug/pprof/profile?seconds=${PPROF_CPU_S}" &
  AUX_PID=$!
fi

ING_RC=0
wait "$ING_PID" || ING_RC=$?
ING_BYTES=$(stat -f%z "$INGESTER_CPU" 2>/dev/null || stat -c%s "$INGESTER_CPU" 2>/dev/null || echo 0)
echo "[$(ts)] ingester CPU captured rc=$ING_RC bytes=$ING_BYTES" >> "$WATCHER_LOG"

if [ "$CAPTURE_AUX" -eq 1 ]; then
  AUX_RC=0
  wait "$AUX_PID" || AUX_RC=$?
  AUX_BYTES=$(stat -f%z "$AUX_CPU" 2>/dev/null || stat -c%s "$AUX_CPU" 2>/dev/null || echo 0)
  echo "[$(ts)] aux CPU captured rc=$AUX_RC bytes=$AUX_BYTES" >> "$WATCHER_LOG"
else
  echo "[$(ts)] aux CPU skipped" >> "$WATCHER_LOG"
fi

# Heap, allocs, goroutine snapshots after the CPU window closes. These are
# one-shot reads (no seconds= parameter) so they finish quickly. We tolerate
# curl failure here too — the eshu stack may have already torn down.
if [ "$CAPTURE_AUX" -eq 1 ]; then
  for kind in heap allocs; do
    curl -sS -o "$PROFILE_DIR/aux-${kind}.pb.gz" "http://${AUX_PPROF}/debug/pprof/${kind}" 2>/dev/null || true
    echo "[$(ts)] aux $kind captured" >> "$WATCHER_LOG"
  done

  curl -sS -o "$PROFILE_DIR/aux-goroutines.txt" "http://${AUX_PPROF}/debug/pprof/goroutine?debug=2" 2>/dev/null || true
  echo "[$(ts)] aux goroutines captured" >> "$WATCHER_LOG"
fi

curl -sS -o "$PROFILE_DIR/ingester-goroutines.txt" "http://${INGESTER_PPROF}/debug/pprof/goroutine?debug=2" 2>/dev/null || true
echo "[$(ts)] ingester goroutines captured" >> "$WATCHER_LOG"

echo "[$(ts)] watcher done" >> "$WATCHER_LOG"
