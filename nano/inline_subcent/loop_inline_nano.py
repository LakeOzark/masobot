#!/usr/bin/env python3
"""loop_inline_nano.py — continuous LLM tuning loop for pattern_inline_subcent_ask gate.

Each iteration:
  1. Pull latest dataset (rebuilt every N hours from kalshi_tape + ws_book_delta)
  2. Show current best gate + metrics to Gemma proposer
  3. Gemma proposes a variant gate (small rule tweak or new rule)
  4. Run harness against full dataset
  5. If F1 > best AND precision >= 0.95, MiniMax reviews; if approved, commit as new best
  6. Sleep, repeat
"""
import argparse, datetime as dt, json, os, re, subprocess, sys, time, urllib.request
from pathlib import Path

ROOT = Path("/home/sean/autobet-v3/nano/inline_subcent")
RUNS = ROOT / "runs"
RUNS.mkdir(exist_ok=True)
BEST = ROOT / "best_inline.json"
BEST_METRICS = ROOT / "best_inline_metrics.json"
LOG = ROOT / "loop.log"

GEMMA_KEY = open(os.path.expanduser("~/.config/gemma/api_key")).read().strip()
MM_KEY    = open(os.path.expanduser("~/.config/minimax/api_key")).read().strip()
GEMMA_MODEL = "gemma-4-31b-it"
MM_MODEL    = "MiniMax-M2.1"
SLEEP = 120
DATASET_REFRESH_HOURS = 2
PRECISION_FLOOR = 0.95

def log(msg):
    ts = dt.datetime.now().strftime("%H:%M:%S")
    line = f"{ts}  {msg}\n"
    print(line, end="", flush=True)
    LOG.write_text((LOG.read_text() if LOG.exists() else "") + line)

def call_gemma(prompt, max_tokens=4000, temperature=0.6):
    url = f"https://generativelanguage.googleapis.com/v1beta/models/{GEMMA_MODEL}:generateContent?key={GEMMA_KEY}"
    body = json.dumps({"contents": [{"role": "user", "parts": [{"text": prompt}]}],
                       "generationConfig": {"temperature": temperature, "maxOutputTokens": max_tokens}}).encode()
    req = urllib.request.Request(url, data=body, headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=120) as r:
        d = json.loads(r.read())
    parts = d.get("candidates", [{}])[0].get("content", {}).get("parts", [])
    return "\n".join(p.get("text", "") for p in parts).strip()

def call_mm(prompt, max_tokens=2000):
    body = json.dumps({"model": MM_MODEL, "max_tokens": max_tokens,
                       "thinking": {"type": "disabled"},
                       "messages": [{"role": "user", "content": prompt}]}).encode()
    req = urllib.request.Request("https://api.minimax.io/anthropic/v1/messages",
                                 data=body, headers={"Content-Type": "application/json",
                                                     "x-api-key": MM_KEY,
                                                     "anthropic-version": "2023-06-01"})
    with urllib.request.urlopen(req, timeout=120) as r:
        d = json.loads(r.read())
    for b in d.get("content", []):
        if b.get("type") == "text": return b["text"].strip()
    return ""

def extract_json(text):
    cleaned = re.sub(r"```(?:json)?", "", text).strip()
    for start in [m.start() for m in re.finditer(r"\{", cleaned)]:
        depth = 0
        for i in range(start, len(cleaned)):
            if cleaned[i] == "{": depth += 1
            elif cleaned[i] == "}":
                depth -= 1
                if depth == 0:
                    try: return json.loads(cleaned[start:i+1])
                    except: break
    raise ValueError("no parseable JSON")

def rebuild_dataset():
    log("rebuilding dataset...")
    r = subprocess.run(["python3", str(ROOT/"build_dataset.py")],
                       capture_output=True, text=True, timeout=600)
    if r.returncode != 0:
        log(f"dataset build err: {r.stderr[:200]}")
        return False
    log(r.stdout.strip().split("\n")[-1])
    return True

def harness_eval(candidate_path):
    out_path = candidate_path.with_suffix(".metrics.json")
    r = subprocess.run(["python3", str(ROOT/"harness_inline.py"),
                        "--candidate", str(candidate_path), "--out", str(out_path)],
                       capture_output=True, text=True, timeout=120)
    if r.returncode != 0:
        return {"error": r.stderr[:200]}
    return json.loads(out_path.read_text())

def propose_variant(best, best_metrics, iter_n):
    available_features = """Event features available in dataset:
  delta (size of ADD), price, side (yes/no), sl, yb, ya, edge_bp,
  spot, strike, depth_60s, adds_5s, cancels_5s, add_vol_5s,
  cancel_vol_5s, prior_delta_same_level
Rules use Python expressions evaluated against an event dict.
Tier structure unchanged — just propose modifications to rule list."""
    prompt = f"""You are tuning a gate for the pattern_inline_subcent_ask Kalshi strategy.

Current best gate ({best.get('name','?')} v{best.get('version',0)}):
{json.dumps(best['rules'], indent=2)}

Current metrics:
{json.dumps(best_metrics, indent=2)}

{available_features}

GOAL: improve F1 while keeping precision >= 0.95. We label POS when an ADD
preceded a whale sub-cent fill within 30s on same ticker/side.

CONTEXT: live deployment is getting 0 fills on dozens of fires. The labels
say our gate is right but live IOCs don't cross. The likely culprit is BID-vs-ASK
ambiguity: our gate fires on ADDs that are bid walls, not takable supply.
A successful variant should bias toward features that distinguish ASK-side
behavior from BID-side behavior (smaller size, cancel-replace pattern,
empty levels, high churn).

Propose ONE variant. Output ONLY a JSON object:
{{
  "name": "short_descriptive_name_v{iter_n}",
  "version": {iter_n},
  "rules": [ ...list of rule expressions... ],
  "hypothesis": "one sentence why this might be better"
}}"""
    try:
        text = call_mm(prompt, max_tokens=2000)
        return extract_json(text)
    except Exception as e:
        log(f"propose err: {e}")
        return None

def review(cand, baseline_m, new_m):
    if new_m.get("f1", 0) <= baseline_m.get("f1", 0):
        return False, "no F1 improvement"
    if new_m.get("precision", 0) < PRECISION_FLOOR:
        return False, f"precision {new_m['precision']:.3f} < {PRECISION_FLOOR}"
    # Ask MiniMax
    prompt = f"""Review whether to commit this gate variant.

Baseline ({baseline_m.get('candidate_name','?')}):
  F1={baseline_m['f1']:.3f}  prec={baseline_m['precision']:.3f}  rec={baseline_m['recall']:.3f}
  fires={baseline_m['fires']}  on dataset_n={baseline_m['dataset_n']}

Proposed ({cand.get('name','?')}):
  F1={new_m['f1']:.3f}  prec={new_m['precision']:.3f}  rec={new_m['recall']:.3f}
  fires={new_m['fires']}
  Hypothesis: {cand.get('hypothesis','(none)')}
  Rules: {json.dumps(cand['rules'])}

Should we commit this? Reply with ONLY 'COMMIT' or 'REJECT: <reason>'."""
    try:
        reply = call_mm(prompt, max_tokens=200)
        if reply.upper().startswith("COMMIT"): return True, reply
        return False, reply
    except Exception as e:
        return False, f"review err: {e}"

def main():
    if not BEST.exists():
        BEST.write_text(json.dumps({"name":"baseline","version":1,
            "rules":["delta>=5","price>=0.001","price<=0.05","sl>=1","sl<=120",
                     "(side=='yes' and yb<=0.10) or (side=='no' and yb>=0.90)"]}, indent=2))
    # baseline metrics
    base = harness_eval(BEST)
    BEST_METRICS.write_text(json.dumps(base, indent=2))
    log(f"loop start — baseline F1={base.get('f1',0):.3f} prec={base.get('precision',0):.3f}")
    last_refresh = time.time()
    it = int(json.loads(BEST.read_text()).get("version", 1)) + 1
    while True:
        if (time.time() - last_refresh) / 3600 >= DATASET_REFRESH_HOURS:
            rebuild_dataset()
            base = harness_eval(BEST)
            BEST_METRICS.write_text(json.dumps(base, indent=2))
            last_refresh = time.time()
            log(f"refresh — baseline F1={base.get('f1',0):.3f}")
        cand = propose_variant(json.loads(BEST.read_text()), base, it)
        if not cand or "rules" not in cand:
            log(f"iter{it}: no valid proposal; sleep")
            time.sleep(SLEEP); continue
        cand_path = RUNS / f"iter_{it:04d}.json"
        cand_path.write_text(json.dumps(cand, indent=2))
        m = harness_eval(cand_path)
        if "error" in m:
            log(f"iter{it}: harness err: {m['error']}")
            time.sleep(SLEEP); it += 1; continue
        ok, why = review(cand, base, m)
        log(f"iter{it}: {cand.get('name','?')[:30]:30s}  F1={m['f1']:.3f} prec={m['precision']:.3f} rec={m['recall']:.3f}  {'✓ COMMIT' if ok else '✗ '+why[:60]}")
        if ok:
            cand["committed_ts"] = int(time.time())
            BEST.write_text(json.dumps(cand, indent=2))
            BEST_METRICS.write_text(json.dumps(m, indent=2))
            base = m
        it += 1
        time.sleep(SLEEP)

if __name__ == "__main__":
    main()
