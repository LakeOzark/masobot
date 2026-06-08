#!/usr/bin/env python3
"""depth_analyzer.py — analyzes ws_book_delta to find the signature of
takable sub-cent supply (CONSUMED ADDs) vs noise (CANCELED ADDs).

Label scheme:
  POS (takable): ADD at sub-cent followed by NEG delta of similar magnitude
                 AT THE SAME LEVEL within 60s, AND a kalshi_tape entry matches.
  NEG (cancel):  ADD at sub-cent followed by NEG delta within 60s, NO tape
                 match — the level was pulled by the maker without crossing.

Computes feature distributions for both classes and runs simple discriminators
to find the gate that maximizes precision (= avoid bid walls).
"""
import sqlite3, json, statistics
from pathlib import Path
from datetime import datetime

DB = "/home/sean/autobet-v3/data/autobet-v3.db"
OUT = Path("/home/sean/autobet-v3/nano/inline_subcent")
COINS = ("BTC", "ETH", "SOL", "DOGE", "XRP", "BNB", "HYPE")

def coin_from_ticker(t):
    for c in COINS:
        if t.startswith(f"KX{c}15M"): return c
    return None

def main():
    con = sqlite3.connect(DB)
    cur = con.cursor()

    # All sub-cent ADDs on BTC/ETH/SOL in last 7 days with delta>=5
    print("loading sub-cent ADDs...")
    adds = cur.execute("""
        SELECT id, ticker, side, price, delta, ts_ms FROM ws_book_delta
        WHERE price BETWEEN 0.001 AND 0.05 AND delta >= 5
          AND ts_ms > (strftime('%s','now') - 7*86400) * 1000
          AND (ticker LIKE 'KXBTC15M%' OR ticker LIKE 'KXETH15M%' OR ticker LIKE 'KXSOL15M%')
    """).fetchall()
    print(f"sub-cent ADDs: {len(adds)}")

    pos, neg, unmatched = [], [], 0
    for i, (rid, ticker, side, price, delta, ts_ms) in enumerate(adds):
        if i % 2000 == 0: print(f"  scanning {i}/{len(adds)}...")
        # Find NEG delta at same level within 60s after
        nxt = cur.execute("""
            SELECT delta, ts_ms FROM ws_book_delta
            WHERE ticker=? AND side=? AND price=? AND delta<0
              AND ts_ms BETWEEN ? AND ?
            ORDER BY ts_ms LIMIT 1
        """, (ticker, side, price, ts_ms+1, ts_ms+60000)).fetchone()
        if not nxt:
            unmatched += 1
            continue
        consumed_delta, consumed_ts = nxt
        # Was there a tape entry at this ticker in ±1s of the consume?
        tape_match = cur.execute("""
            SELECT 1 FROM kalshi_tape
            WHERE ticker=? AND ts BETWEEN ? AND ?
              AND count > 0 LIMIT 1
        """, (ticker, (consumed_ts//1000)-1, (consumed_ts//1000)+1)).fetchone()
        rec = {
            "ticker": ticker, "coin": coin_from_ticker(ticker),
            "side": side, "price": price, "delta": delta, "ts_ms": ts_ms,
            "consumed_delta": consumed_delta, "consumed_ts": consumed_ts,
            "lifespan_ms": consumed_ts - ts_ms,
        }
        if tape_match:
            pos.append(rec)
        else:
            neg.append(rec)

    print(f"\nPOS (consumed, matched tape): {len(pos)}")
    print(f"NEG (canceled, no tape):       {len(neg)}")
    print(f"unmatched (still resting/never crossed): {unmatched}")

    # Feature distributions
    def show(name, lst, key):
        vals = sorted([r[key] for r in lst])
        if not vals: return
        n = len(vals)
        print(f"  {name:5s} {key:18s} p10={vals[n//10]:>8.2f} p50={vals[n//2]:>8.2f} p90={vals[9*n//10]:>8.2f}")

    print("\nFeature distributions:")
    for k in ("delta", "price", "lifespan_ms"):
        show("POS", pos, k)
        show("NEG", neg, k)
        print()

    # Side breakdown — is one side dominant?
    print("\nPOS by side:")
    for sd in ("yes","no"):
        c = sum(1 for r in pos if r["side"]==sd)
        print(f"  side={sd}  n={c}  ({100*c/max(len(pos),1):.1f}%)")
    print("NEG by side:")
    for sd in ("yes","no"):
        c = sum(1 for r in neg if r["side"]==sd)
        print(f"  side={sd}  n={c}  ({100*c/max(len(neg),1):.1f}%)")

    # Discriminator test: can a simple rule isolate POS with high precision?
    print("\nSimple discriminator tests:")
    for delta_max in (50, 100, 200, 500, 1000):
        for lifespan_max in (1000, 5000, 30000):
            p = sum(1 for r in pos if r["delta"]<=delta_max and r["lifespan_ms"]<=lifespan_max)
            n = sum(1 for r in neg if r["delta"]<=delta_max and r["lifespan_ms"]<=lifespan_max)
            total = p + n
            if total < 20: continue
            prec = p / total
            print(f"  delta<={delta_max:>4d} lifespan<={lifespan_max:>5d}ms  fires={total}  POS={p}  prec={prec:.3f}")

    # Save dataset
    out_path = OUT / "depth_dataset.jsonl"
    with open(out_path, "w") as f:
        for r in pos: f.write(json.dumps({**r, "label": 1}) + "\n")
        for r in neg: f.write(json.dumps({**r, "label": 0}) + "\n")
    print(f"\nwrote {len(pos)+len(neg)} events → {out_path}")

if __name__ == "__main__":
    main()
