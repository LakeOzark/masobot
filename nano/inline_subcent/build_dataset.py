#!/usr/bin/env python3
"""build_dataset.py — labels sub-cent ADD events as POS (preceded a winning-side
whale sub-cent fill) or NEG (didn't).

POS = real ASK supply that got taken by ox/szg/other whales at sub-cent on winning side
NEG = ADDs that sat around or got self-canceled; likely BID walls

Features computed for each event so loop can learn discrimination.
"""
import sqlite3, json, sys
from datetime import datetime
from pathlib import Path

DB = "/home/sean/autobet-v3/data/autobet-v3.db"
OUT_DIR = Path("/home/sean/autobet-v3/nano/inline_subcent")
OUT_DIR.mkdir(parents=True, exist_ok=True)

WINNING_SIDE_NICKS = ("missing.ox", "szg.szg", "smedtoshi", "rkg1", "16rainman")
LOOKBACK_MS = 30000  # ADD must be within 30s before whale fill to be labeled POS

def parse_create_date(cd):
    if not cd: return None
    try: return int(datetime.fromisoformat(cd.replace("Z","+00:00")).timestamp()*1000)
    except: return None

def coin_from_ticker(t):
    for c in ("BTC","ETH","SOL","DOGE","XRP","BNB","HYPE"):
        if t.startswith(f"KX{c}15M"): return c
    return None

def fetch_winning_side_subcent_fills(con):
    """Whale fills at price=0 on the WINNING side (yb<=0.10 NO or yb>=0.90 YES).
    Returns (ticker, side, count, fill_ms, yb_at_fill, taker_nick) tuples."""
    cur = con.cursor()
    rows = cur.execute(f"""
        SELECT t.ticker, t.taker_side, t.count, t.create_date, t.taker_nick
        FROM kalshi_tape t
        WHERE t.taker_nick IN ({','.join('?'*len(WINNING_SIDE_NICKS))})
          AND t.price_cents = 0 AND t.count > 0
          AND t.create_date IS NOT NULL AND t.create_date != ''
    """, WINNING_SIDE_NICKS).fetchall()
    out = []
    for ticker, side, cnt, cd, nick in rows:
        fill_ms = parse_create_date(cd)
        if fill_ms is None: continue
        # check yb at fill via nearest kalshi_ticks within 30s
        snap = cur.execute("""
            SELECT yes_bid FROM kalshi_ticks
            WHERE ticker=? AND ts BETWEEN ? AND ?
            ORDER BY abs(ts - ?) LIMIT 1
        """, (ticker, (fill_ms//1000)-30, (fill_ms//1000)+30, fill_ms//1000)).fetchone()
        if not snap: continue
        yb = snap[0]
        winning_side = None
        if side == "no" and yb <= 0.10: winning_side = "no"
        elif side == "yes" and yb >= 0.90: winning_side = "yes"
        if winning_side is None: continue
        out.append((ticker, side, cnt, fill_ms, yb, nick))
    return out

def features_at_event(con, ticker, side, price, delta, ts_ms):
    """Return feature dict computed from data available at event time."""
    cur = con.cursor()
    # snap at event
    snap = cur.execute("""
        SELECT yes_bid, yes_ask, last_price, coin_price, close_utc
        FROM kalshi_ticks WHERE ticker=? AND ts BETWEEN ? AND ?
        ORDER BY abs(ts - ?) LIMIT 1
    """, (ticker, (ts_ms//1000)-30, (ts_ms//1000)+30, ts_ms//1000)).fetchone()
    if not snap: return None
    yb, ya, lp, strike, close_utc = snap
    sl = close_utc - (ts_ms//1000)
    # depth at this exact price level (cumulative net delta last 60s)
    depth = cur.execute("""
        SELECT COALESCE(SUM(delta),0) FROM ws_book_delta
        WHERE ticker=? AND side=? AND price=?
          AND ts_ms BETWEEN ? AND ?
    """, (ticker, side, price, ts_ms-60000, ts_ms)).fetchone()[0]
    # churn last 5s: count of ADD events and CANCEL events at sub-cent same side
    churn = cur.execute("""
        SELECT SUM(CASE WHEN delta>0 THEN 1 ELSE 0 END) adds,
               SUM(CASE WHEN delta<0 THEN 1 ELSE 0 END) cancels,
               SUM(CASE WHEN delta>0 THEN delta ELSE 0 END) add_vol,
               SUM(CASE WHEN delta<0 THEN -delta ELSE 0 END) cancel_vol
        FROM ws_book_delta
        WHERE ticker=? AND side=? AND price BETWEEN 0.001 AND 0.05
          AND ts_ms BETWEEN ? AND ?
    """, (ticker, side, ts_ms-5000, ts_ms)).fetchone()
    adds_5s, cancels_5s, add_vol_5s, cancel_vol_5s = churn or (0,0,0,0)
    # immediate prior event same level (was it a cancel?)
    prior = cur.execute("""
        SELECT delta FROM ws_book_delta
        WHERE ticker=? AND side=? AND price=? AND ts_ms<?
        ORDER BY ts_ms DESC LIMIT 1
    """, (ticker, side, price, ts_ms)).fetchone()
    prior_delta = prior[0] if prior else 0
    return {
        "ticker": ticker, "side": side, "price": price, "delta": delta,
        "ts_ms": ts_ms,
        "yb": yb, "ya": ya, "sl": sl,
        "spot": lp, "strike": strike,
        "edge_bp": ((strike - lp)/strike*10000) if (side=="no" and strike and lp) else
                   ((lp - strike)/strike*10000) if (side=="yes" and strike and lp) else 0,
        "depth_60s": depth,
        "adds_5s": adds_5s or 0, "cancels_5s": cancels_5s or 0,
        "add_vol_5s": add_vol_5s or 0, "cancel_vol_5s": cancel_vol_5s or 0,
        "prior_delta_same_level": prior_delta,
    }

def main():
    con = sqlite3.connect(DB)
    print("fetching whale winning-side sub-cent fills...", flush=True)
    fills = fetch_winning_side_subcent_fills(con)
    print(f"whale fills: {len(fills)}", flush=True)

    cur = con.cursor()
    pos_events = []
    seen_keys = set()
    for ticker, side, cnt, fill_ms, yb, nick in fills:
        # ADD events at sub-cent same side within 30s before
        adds = cur.execute("""
            SELECT price, delta, ts_ms FROM ws_book_delta
            WHERE ticker=? AND side=? AND price BETWEEN 0.001 AND 0.05
              AND delta > 0
              AND ts_ms BETWEEN ? AND ?
            ORDER BY ts_ms
        """, (ticker, side, fill_ms-LOOKBACK_MS, fill_ms)).fetchall()
        for price, delta, ts_ms in adds:
            key = (ticker, side, price, ts_ms)
            if key in seen_keys: continue
            seen_keys.add(key)
            f = features_at_event(con, ticker, side, price, delta, ts_ms)
            if f:
                f["label"] = 1
                f["whale"] = nick
                pos_events.append(f)
    print(f"POS events labeled: {len(pos_events)}", flush=True)

    # NEG sampling: ADDs at sub-cent on winning-side regime where NO whale sub-cent fill
    # followed within 60s. Random sample to keep dataset balanced.
    print("sampling NEG events...", flush=True)
    neg_events = []
    # Get a pool of candidate ADD events: delta>0 sub-cent, both directions (filter regime later)
    candidates = cur.execute("""
        SELECT ticker, side, price, delta, ts_ms FROM ws_book_delta
        WHERE price BETWEEN 0.001 AND 0.05 AND delta > 0
          AND delta >= 5
        ORDER BY RANDOM() LIMIT 5000
    """).fetchall()
    print(f"candidate pool: {len(candidates)}", flush=True)
    for ticker, side, price, delta, ts_ms in candidates:
        if coin_from_ticker(ticker) not in ("BTC","ETH","SOL"): continue
        # check regime: must be winning-side at event time
        snap = cur.execute("""
            SELECT yes_bid FROM kalshi_ticks WHERE ticker=? AND ts BETWEEN ? AND ?
            ORDER BY abs(ts - ?) LIMIT 1
        """, (ticker, (ts_ms//1000)-30, (ts_ms//1000)+30, ts_ms//1000)).fetchone()
        if not snap: continue
        yb = snap[0]
        regime_ok = (side=="no" and yb<=0.10) or (side=="yes" and yb>=0.90)
        if not regime_ok: continue
        # confirm NO whale sub-cent fill within 60s after this ADD
        next_whale = cur.execute(f"""
            SELECT 1 FROM kalshi_tape
            WHERE ticker=? AND taker_side=? AND price_cents=0 AND count>0
              AND taker_nick IN ({','.join('?'*len(WINNING_SIDE_NICKS))})
              AND ts BETWEEN ? AND ? LIMIT 1
        """, (ticker, side, *WINNING_SIDE_NICKS, ts_ms//1000, ts_ms//1000 + 60)).fetchone()
        if next_whale: continue  # this was actually a positive setup
        f = features_at_event(con, ticker, side, price, delta, ts_ms)
        if f:
            f["label"] = 0
            f["whale"] = ""
            neg_events.append(f)
        if len(neg_events) >= len(pos_events) * 3:
            break  # ~3x neg to pos
    print(f"NEG events labeled: {len(neg_events)}", flush=True)

    out_path = OUT_DIR / "dataset.jsonl"
    with open(out_path, "w") as f:
        for e in pos_events + neg_events:
            f.write(json.dumps(e) + "\n")
    print(f"wrote {len(pos_events)+len(neg_events)} events → {out_path}", flush=True)
    # quick summary
    print()
    print("POS feature snapshot:")
    if pos_events:
        for k in ("delta","depth_60s","adds_5s","cancels_5s","prior_delta_same_level"):
            vals = sorted(e[k] for e in pos_events if e.get(k) is not None)
            if vals:
                m = vals[len(vals)//2]
                print(f"  {k:25s}  median={m:>10.2f}  n={len(vals)}")
    print("NEG feature snapshot:")
    if neg_events:
        for k in ("delta","depth_60s","adds_5s","cancels_5s","prior_delta_same_level"):
            vals = sorted(e[k] for e in neg_events if e.get(k) is not None)
            if vals:
                m = vals[len(vals)//2]
                print(f"  {k:25s}  median={m:>10.2f}  n={len(vals)}")

if __name__ == "__main__":
    main()
