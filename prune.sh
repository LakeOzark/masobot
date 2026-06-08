#!/bin/bash
# Hourly DB prune + safety guards for autobet-v3.
# v2 — added emergency-prune mode, row-count cap, weekly VACUUM, disk alerts.
set -u

DB="${AUTOBET_DB:-/home/sean/autobet-v3/data/autobet-v3.db}"
LOG="${AUTOBET_PRUNE_LOG:-/home/sean/autobet-v3/prune.log}"
# Normal retention is 12h. Emergency mode (disk > 85% used) drops to 4h.
RETAIN_HOURS_NORMAL=12
RETAIN_HOURS_EMERGENCY=4
# Hard row caps — DELETE oldest rows if table exceeds these. Safety net.
MAX_BOOK_ROWS=3000000
MAX_TICKS_ROWS=500000
MAX_TAPE_ROWS=1500000

ts() { date '+%Y-%m-%dT%H:%M:%S'; }
log() { echo "[$(ts)] $*" >> "$LOG"; }

[ -f "$DB" ] || { log "skip: DB missing $DB"; exit 0; }

AVAIL_KB=$(df -P "$DB" | awk 'NR==2 {print $4}')
PCT_USED=$(df -P "$DB" | awk 'NR==2 {gsub("%",""); print $5}')

if [ "$AVAIL_KB" -lt 102400 ]; then
  log "ABORT: only ${AVAIL_KB}KB free — too tight for safe prune"
  exit 1
fi

# Emergency mode when disk > 85% used.
RETAIN_HOURS=$RETAIN_HOURS_NORMAL
if [ "$PCT_USED" -gt 85 ]; then
  RETAIN_HOURS=$RETAIN_HOURS_EMERGENCY
  log "EMERGENCY mode: disk=${PCT_USED}% retain=${RETAIN_HOURS}h"
fi

CUTOFF_MS=$(( $(date +%s) * 1000 - RETAIN_HOURS * 3600 * 1000 ))
CUTOFF_S=$(( $(date +%s) - RETAIN_HOURS * 3600 ))

BEFORE=$(stat -c '%s' "$DB" 2>/dev/null || echo 0)
WAL_BEFORE=$(stat -c '%s' "${DB}-wal" 2>/dev/null || echo 0)

# Time-based prune.
for tbl_col in "ws_book_delta:ts_ms:$CUTOFF_MS" "kalshi_ticks:ts:$CUTOFF_S" "kalshi_tape:ts:$CUTOFF_S" "ws_trades:ts_us:$(($CUTOFF_MS * 1000))" "coin_spot:ts:$CUTOFF_S"; do
  tbl=$(echo "$tbl_col" | cut -d: -f1)
  col=$(echo "$tbl_col" | cut -d: -f2)
  cutoff=$(echo "$tbl_col" | cut -d: -f3)
  total=0
  while :; do
    deleted=$(sqlite3 -cmd '.timeout 300000' "$DB" \
      "DELETE FROM $tbl WHERE rowid IN (SELECT rowid FROM $tbl WHERE $col < $cutoff LIMIT 50000); SELECT changes();" 2>>"$LOG")
    if [ -z "$deleted" ] || [ "$deleted" -eq 0 ]; then break; fi
    total=$((total + deleted))
    sleep 0.3
  done
  [ "$total" -gt 0 ] && log "time-prune $tbl: $total rows"
done

# Row-cap safety: if table still too big, delete oldest N until under cap.
for tbl_col_max in "ws_book_delta:ts_ms:$MAX_BOOK_ROWS" "kalshi_ticks:ts:$MAX_TICKS_ROWS" "kalshi_tape:ts:$MAX_TAPE_ROWS" "ws_trades:ts_us:1500000" "coin_spot:ts:200000"; do
  tbl=$(echo "$tbl_col_max" | cut -d: -f1)
  col=$(echo "$tbl_col_max" | cut -d: -f2)
  cap=$(echo "$tbl_col_max" | cut -d: -f3)
  count=$(sqlite3 -cmd '.timeout 60000' "$DB" "SELECT COUNT(*) FROM $tbl" 2>>"$LOG")
  if [ -n "$count" ] && [ "$count" -gt "$cap" ]; then
    excess=$((count - cap))
    log "cap-trim $tbl: count=$count cap=$cap excess=$excess"
    while [ "$excess" -gt 0 ]; do
      batch=$([ "$excess" -lt 50000 ] && echo "$excess" || echo 50000)
      sqlite3 -cmd '.timeout 300000' "$DB" \
        "DELETE FROM $tbl WHERE rowid IN (SELECT rowid FROM $tbl ORDER BY $col LIMIT $batch);" 2>>"$LOG"
      excess=$((excess - batch))
      sleep 0.3
    done
  fi
done

# WAL checkpoint — RESTART works alongside live readers/writers.
sqlite3 -cmd '.timeout 60000' "$DB" 'PRAGMA wal_checkpoint(RESTART);' >> "$LOG" 2>&1

AFTER=$(stat -c '%s' "$DB" 2>/dev/null || echo 0)
WAL_AFTER=$(stat -c '%s' "${DB}-wal" 2>/dev/null || echo 0)
PCT_AFTER=$(df -P "$DB" | awk 'NR==2 {gsub("%",""); print $5}')
log "done db=$BEFORE->$AFTER wal=$WAL_BEFORE->$WAL_AFTER disk=${PCT_USED}->${PCT_AFTER}%"

# Weekly VACUUM (Sundays 06:15) to reclaim DB file space.
if [ "$(date +%u)" = "7" ] && [ "$(date +%H)" = "06" ]; then
  log "weekly VACUUM start"
  sqlite3 -cmd '.timeout 1800000' "$DB" 'VACUUM;' >> "$LOG" 2>&1
  log "weekly VACUUM done size=$(stat -c '%s' "$DB")"
fi

# Rotate own log (keep last ~50KB).
if [ -f "$LOG" ] && [ "$(stat -c '%s' "$LOG")" -gt 51200 ]; then
  tail -c 25600 "$LOG" > "${LOG}.tmp" && mv "${LOG}.tmp" "$LOG"
fi
