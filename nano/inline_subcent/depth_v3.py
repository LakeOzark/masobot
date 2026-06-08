#!/usr/bin/env python3
"""depth_analyzer_v3 — sample 50K consumed ADDs, tape-match each via indexed lookup."""
import sqlite3, json, random
from pathlib import Path
OUT = Path("/home/sean/autobet-v3/nano/inline_subcent")
DB = "/home/sean/autobet-v3/data/autobet-v3.db"

def main():
    con = sqlite3.connect(DB)
    cur = con.cursor()
    print("loading consumed sub-cent ADD events (with consume_ts) via SQL pass...", flush=True)
    rows = cur.execute("""
      WITH adds AS (
        SELECT id, ticker, side, price, delta, ts_ms
        FROM ws_book_delta
        WHERE price BETWEEN 0.001 AND 0.05 AND delta >= 5
          AND ts_ms > (strftime('%s','now') - 7*86400) * 1000
          AND (ticker LIKE 'KXBTC15M%' OR ticker LIKE 'KXETH15M%' OR ticker LIKE 'KXSOL15M%')
      )
      SELECT a.ticker, a.side, a.price, a.delta, a.ts_ms,
        (SELECT ts_ms FROM ws_book_delta b
         WHERE b.ticker=a.ticker AND b.side=a.side AND b.price=a.price
           AND b.delta<0 AND b.ts_ms BETWEEN a.ts_ms+1 AND a.ts_ms+60000
         ORDER BY ts_ms LIMIT 1) consume_ts
      FROM adds a
      ORDER BY RANDOM() LIMIT 50000
    """).fetchall()
    print(f"sampled: {len(rows)}", flush=True)

    pos = []; neg = []; unmatched = 0
    for i, (ticker, side, price, delta, ts_ms, consume_ts) in enumerate(rows):
        if i % 5000 == 0: print(f"  tape-check {i}/{len(rows)}...", flush=True)
        if consume_ts is None:
            unmatched += 1; continue
        tape = cur.execute("""
          SELECT 1 FROM kalshi_tape
          WHERE ticker=? AND count>0 AND ts BETWEEN ? AND ? LIMIT 1
        """, (ticker, (consume_ts//1000)-1, (consume_ts//1000)+1)).fetchone()
        rec = (ticker, side, price, delta, ts_ms, consume_ts)
        (pos if tape else neg).append(rec)

    print(f"\nPOS (consumed + tape match): {len(pos)}", flush=True)
    print(f"NEG (canceled, no tape):     {len(neg)}", flush=True)
    print(f"unmatched (no consume in 60s): {unmatched}", flush=True)

    def F(r): return {"ticker":r[0],"side":r[1],"price":r[2],"delta":r[3],"ts_ms":r[4],"consume_ts":r[5],"lifespan_ms":r[5]-r[4]}
    def show(name, lst, key):
        vals = sorted([F(r)[key] for r in lst])
        if not vals: return
        n = len(vals)
        print(f"  {name:5s} {key:14s} p10={vals[n//10]:>10.2f} p50={vals[n//2]:>10.2f} p90={vals[9*n//10]:>10.2f} max={vals[-1]:>10.2f}")

    print("\nFeature distributions:")
    for k in ("delta","price","lifespan_ms"):
        show("POS", pos, k); show("NEG", neg, k); print()
    print("By side:")
    for label, lst in (("POS",pos),("NEG",neg)):
        tot = max(len(lst),1)
        for sd in ("yes","no"):
            c = sum(1 for r in lst if r[1]==sd)
            print(f"  {label} side={sd}  n={c}  ({100*c/tot:.1f}%)")

    print("\nDiscriminator tests (rule: delta<=DM AND lifespan<=LM AND side filter):")
    print(f"  {'delta_max':>9} {'life_ms':>9} {'side':>4} {'fires':>6} {'POS':>6} {'NEG':>6} {'prec':>6}")
    for sd_filter in (None, "yes", "no"):
        for dm in (50, 100, 200, 500, 1000, 5000):
            for lm in (500, 2000, 10000, 60000):
                p = sum(1 for r in pos if r[3]<=dm and (r[5]-r[4])<=lm and (sd_filter is None or r[1]==sd_filter))
                n = sum(1 for r in neg if r[3]<=dm and (r[5]-r[4])<=lm and (sd_filter is None or r[1]==sd_filter))
                tot = p+n
                if tot < 50: continue
                prec = p/tot
                sd_label = sd_filter or "any"
                if prec >= 0.5:
                    print(f"  {dm:>9} {lm:>9} {sd_label:>4} {tot:>6} {p:>6} {n:>6} {prec:>6.3f}")

    with open(OUT/"depth_dataset.jsonl","w") as f:
        for r in pos: f.write(json.dumps({**F(r),"label":1})+"\n")
        for r in neg: f.write(json.dumps({**F(r),"label":0})+"\n")
    print(f"\nwrote → depth_dataset.jsonl", flush=True)

if __name__ == "__main__": main()
