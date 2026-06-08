#!/usr/bin/env python3
"""depth_analyzer_v2.py — single-pass SQL aggregation, no Python loop over events."""
import sqlite3, json
from pathlib import Path
OUT = Path("/home/sean/autobet-v3/nano/inline_subcent")
DB = "/home/sean/autobet-v3/data/autobet-v3.db"

def main():
    con = sqlite3.connect(DB)
    cur = con.cursor()
    print("creating temp ADDs table...", flush=True)
    cur.execute("DROP TABLE IF EXISTS tmp_adds")
    cur.execute("""
      CREATE TEMP TABLE tmp_adds AS
      SELECT id, ticker, side, price, delta, ts_ms
      FROM ws_book_delta
      WHERE price BETWEEN 0.001 AND 0.05 AND delta >= 5
        AND ts_ms > (strftime('%s','now') - 7*86400) * 1000
        AND (ticker LIKE 'KXBTC15M%' OR ticker LIKE 'KXETH15M%' OR ticker LIKE 'KXSOL15M%')
    """)
    cur.execute("CREATE INDEX tmp_adds_lookup ON tmp_adds(ticker, side, price, ts_ms)")
    n = cur.execute("SELECT count(*) FROM tmp_adds").fetchone()[0]
    print(f"ADDs to analyze: {n}", flush=True)

    print("computing next-consume per ADD...", flush=True)
    # For each ADD find first NEG delta at same (ticker,side,price) within 60s after
    cur.execute("DROP TABLE IF EXISTS tmp_consume")
    cur.execute("""
      CREATE TEMP TABLE tmp_consume AS
      SELECT a.id add_id, a.ticker, a.side, a.price, a.delta, a.ts_ms,
             (SELECT b.ts_ms FROM ws_book_delta b
              WHERE b.ticker=a.ticker AND b.side=a.side AND b.price=a.price
                AND b.delta<0 AND b.ts_ms BETWEEN a.ts_ms+1 AND a.ts_ms+60000
              ORDER BY b.ts_ms LIMIT 1) consume_ts
      FROM tmp_adds a
    """)
    cur.execute("CREATE INDEX tmp_consume_t ON tmp_consume(ticker, consume_ts)")

    matched = cur.execute("SELECT count(*) FROM tmp_consume WHERE consume_ts IS NOT NULL").fetchone()[0]
    unmatched = cur.execute("SELECT count(*) FROM tmp_consume WHERE consume_ts IS NULL").fetchone()[0]
    print(f"ADDs with consume within 60s: {matched}", flush=True)
    print(f"ADDs unmatched (still resting or expired): {unmatched}", flush=True)

    # Tag with tape match (POS if a kalshi_tape entry exists at ticker within ±1s of consume)
    print("checking tape matches...", flush=True)
    rows = cur.execute("""
      SELECT c.add_id, c.ticker, c.side, c.price, c.delta, c.ts_ms, c.consume_ts,
             EXISTS(
               SELECT 1 FROM kalshi_tape t
               WHERE t.ticker = c.ticker AND t.count > 0
                 AND t.ts BETWEEN (c.consume_ts/1000)-1 AND (c.consume_ts/1000)+1
             ) tape_match
      FROM tmp_consume c
      WHERE c.consume_ts IS NOT NULL
    """).fetchall()

    pos = [r for r in rows if r[7] == 1]
    neg = [r for r in rows if r[7] == 0]
    print(f"\nPOS (consumed, tape match): {len(pos)}", flush=True)
    print(f"NEG (canceled, no tape):    {len(neg)}", flush=True)

    def fields(R):
        return {
            "ticker": R[1], "side": R[2], "price": R[3], "delta": R[4],
            "ts_ms": R[5], "consume_ts": R[6],
            "lifespan_ms": R[6] - R[5],
        }
    def show(name, lst, key):
        vals = sorted([fields(r)[key] for r in lst])
        if not vals: return
        n = len(vals)
        print(f"  {name:5s} {key:14s} p10={vals[n//10]:>10.2f} p50={vals[n//2]:>10.2f} p90={vals[9*n//10]:>10.2f} max={vals[-1]:>10.2f}")

    print("\nFeature distributions:")
    for k in ("delta","price","lifespan_ms"):
        show("POS", pos, k); show("NEG", neg, k); print()

    print("By side:")
    for label, lst in (("POS",pos),("NEG",neg)):
        for sd in ("yes","no"):
            c = sum(1 for r in lst if r[2]==sd)
            tot = max(len(lst),1)
            print(f"  {label} side={sd}  n={c}  ({100*c/tot:.1f}%)")

    print("\nDiscriminator tests (rule fires only if delta<=DM AND lifespan<=LM):")
    print(f"  {'delta_max':>10} {'life_ms':>10} {'fires':>6} {'pos':>6} {'neg':>6} {'prec':>6}")
    for dm in (20, 50, 100, 200, 500, 1000):
        for lm in (500, 2000, 10000, 60000):
            p = sum(1 for r in pos if r[4]<=dm and (r[6]-r[5])<=lm)
            n = sum(1 for r in neg if r[4]<=dm and (r[6]-r[5])<=lm)
            tot = p+n
            if tot < 10: continue
            prec = p/tot
            print(f"  {dm:>10} {lm:>10} {tot:>6} {p:>6} {n:>6} {prec:>6.3f}")

    out_path = OUT / "depth_dataset.jsonl"
    with open(out_path,"w") as f:
        for r in pos: f.write(json.dumps({**fields(r),"label":1})+"\n")
        for r in neg: f.write(json.dumps({**fields(r),"label":0})+"\n")
    print(f"\nwrote {len(pos)+len(neg)} → {out_path}", flush=True)

if __name__ == "__main__": main()
