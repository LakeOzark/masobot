#!/usr/bin/env python3
"""Forecast writer — keeps forecast_predictions and forecast_cells current.

For every settled KX{coin}15M-... market in market_results that's not yet in
forecast_predictions:
  1. Parse ticker → coin + close timestamp (ET in ticker → UTC unix)
  2. Compute CDT dow/hour/minute (Sun=0..Sat=6) — matches forecast_cells keying
  3. Look up the cell's current (alpha, beta, p_post, p_lower, n)
  4. INSERT a forecast_predictions row with that p_post + actual_yes from result
  5. Bayesian-update the cell: alpha+=1 if YES, beta+=1 if NO; recompute p_post,
     p_lower, last_update.

Idempotent — skips (coin, window_ts) pairs already present in forecast_predictions.
Cron every 5 min.
"""
import sqlite3
import re
import sys
from datetime import datetime, timezone
from zoneinfo import ZoneInfo

DB = '/home/sean/autobet-v3/data/autobet-v3.db'
ET = ZoneInfo('America/New_York')
CT = ZoneInfo('America/Chicago')
UTC = timezone.utc

MONTH = {'JAN':1,'FEB':2,'MAR':3,'APR':4,'MAY':5,'JUN':6,
         'JUL':7,'AUG':8,'SEP':9,'OCT':10,'NOV':11,'DEC':12}
COINS = {'BTC','ETH','SOL','XRP','DOGE','BNB','HYPE'}

# KXETH15M-26MAY270845-45  → coin=ETH, close at 2026-05-27 08:45 ET
TICKER_RE = re.compile(r'^KX([A-Z]+)15M-(\d{2})([A-Z]{3})(\d{2})(\d{4})-')

def parse_ticker(t):
    m = TICKER_RE.match(t)
    if not m: return None
    coin, yy, mmm, dd, hhmm = m.groups()
    if coin not in COINS or mmm not in MONTH:
        return None
    close_et = datetime(2000+int(yy), MONTH[mmm], int(dd),
                        int(hhmm[:2]), int(hhmm[2:]), tzinfo=ET)
    close_ct = close_et.astimezone(CT)
    return {
        'coin': coin,
        'window_ts': int(close_et.astimezone(UTC).timestamp()),
        'dow': (close_ct.weekday() + 1) % 7,   # Mon=0..Sun=6 → Sun=0..Sat=6
        'hour': close_ct.hour,
        'minute': close_ct.minute,
    }

def wilson_lower(alpha, beta, z=1.96):
    n = alpha + beta
    if n <= 0:
        return 0.0
    p = alpha / n
    rad = ((p*(1-p) + z*z/(4*n)) / n) ** 0.5
    return max(0.0, (p + z*z/(2*n) - z*rad) / (1 + z*z/n))

def main():
    con = sqlite3.connect(DB, timeout=30)
    con.row_factory = sqlite3.Row

    rows = con.execute("""
        SELECT ticker, result
        FROM market_results
        WHERE ticker LIKE 'KX%15M-%'
          AND result IN ('YES','NO')
        ORDER BY fetched_at ASC
    """).fetchall()

    inserted = skipped = no_cell = bad_ticker = 0

    for r in rows:
        info = parse_ticker(r['ticker'])
        if not info:
            bad_ticker += 1
            continue
        existing = con.execute(
            "SELECT 1 FROM forecast_predictions WHERE coin=? AND window_ts=?",
            (info['coin'], info['window_ts'])).fetchone()
        if existing:
            skipped += 1
            continue
        cell = con.execute("""
            SELECT alpha, beta, p_post, p_lower, n
            FROM forecast_cells
            WHERE coin=? AND dow=? AND hour=? AND minute=?""",
            (info['coin'], info['dow'], info['hour'], info['minute'])).fetchone()
        if not cell:
            no_cell += 1
            continue
        actual = 1 if r['result'] == 'YES' else 0
        p_post = cell['p_post']
        squared_err = (p_post - actual) ** 2 if p_post is not None else None
        now_iso = datetime.now(UTC).strftime('%Y-%m-%dT%H:%M:%SZ')

        con.execute("""
            INSERT INTO forecast_predictions
                (ts, coin, window_ts, dow, hour, minute,
                 p_post, p_lower, n, actual_yes, squared_error, resolved_at)
            VALUES (?,?,?,?,?,?,?,?,?,?,?,?)""",
            (now_iso, info['coin'], info['window_ts'],
             info['dow'], info['hour'], info['minute'],
             p_post, cell['p_lower'], cell['n'],
             actual, squared_err, now_iso))

        new_alpha = (cell['alpha'] or 1) + (1 if actual else 0)
        new_beta  = (cell['beta']  or 1) + (0 if actual else 1)
        new_n     = (cell['n']     or 0) + 1
        new_pp    = new_alpha / (new_alpha + new_beta)
        new_pl    = wilson_lower(new_alpha, new_beta)

        con.execute("""
            UPDATE forecast_cells
            SET alpha=?, beta=?, p_post=?, p_lower=?, n=?, last_update=?
            WHERE coin=? AND dow=? AND hour=? AND minute=?""",
            (new_alpha, new_beta, new_pp, new_pl, new_n,
             int(datetime.now(UTC).timestamp()),
             info['coin'], info['dow'], info['hour'], info['minute']))

        inserted += 1

    con.commit()
    con.close()
    print(f"{datetime.now().isoformat(timespec='seconds')} "
          f"forecast_writer: inserted={inserted} skipped={skipped} "
          f"no_cell={no_cell} bad_ticker={bad_ticker} total={len(rows)}")

if __name__ == '__main__':
    sys.exit(main() or 0)
