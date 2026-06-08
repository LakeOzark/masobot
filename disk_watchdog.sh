#!/bin/bash
# Disk watchdog for autobet-v3. Runs every 5 min via cron.
# If disk > 90% used, runs prune.sh immediately (out-of-band).
# If disk > 95% used and bot is up, log critical alert (visible in journalctl/log).
set -u

DB="${AUTOBET_DB:-/home/sean/autobet-v3/data/autobet-v3.db}"
PRUNE="${AUTOBET_PRUNE:-/home/sean/autobet-v3/prune.sh}"
LOG="${AUTOBET_PRUNE_LOG:-/home/sean/autobet-v3/prune.log}"

[ -f "$DB" ] || exit 0

PCT=$(df -P "$DB" | awk 'NR==2 {gsub("%",""); print $5}')
ts() { date '+%Y-%m-%dT%H:%M:%S'; }

if [ "$PCT" -gt 95 ]; then
  echo "[$(ts)] WATCHDOG CRITICAL: disk=${PCT}% — running emergency prune" >> "$LOG"
  "$PRUNE"
elif [ "$PCT" -gt 90 ]; then
  echo "[$(ts)] WATCHDOG WARN: disk=${PCT}% — running early prune" >> "$LOG"
  "$PRUNE"
fi
