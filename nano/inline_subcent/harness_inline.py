#!/usr/bin/env python3
"""harness_inline.py — apply a candidate gate to dataset, emit metrics.

Candidate is a JSON spec with rules. Each rule is a python expression
evaluated against an event dict. Gate FIRES if all rules return True.
"""
import json, sys, argparse, math
from pathlib import Path

ROOT = Path("/home/sean/autobet-v3/nano/inline_subcent")
DEFAULT_DATASET = ROOT / "dataset.jsonl"

def load_dataset(path):
    out = []
    with open(path) as f:
        for line in f:
            line = line.strip()
            if line: out.append(json.loads(line))
    return out

def safe_eval(expr, event):
    """Evaluate gate expression in restricted namespace."""
    safe_globals = {"__builtins__": {}, "abs": abs, "min": min, "max": max, "math": math}
    try:
        return bool(eval(expr, safe_globals, event))
    except Exception as e:
        return None  # rule errored → treat as filter-fail

def score_gate(events, rules):
    tp = fp = fn = tn = errors = 0
    for ev in events:
        fires = True
        for rule in rules:
            r = safe_eval(rule, ev)
            if r is None: errors += 1; fires = False; break
            if not r: fires = False; break
        label = ev.get("label", 0)
        if fires and label==1: tp += 1
        elif fires and label==0: fp += 1
        elif (not fires) and label==1: fn += 1
        else: tn += 1
    prec = tp / max(tp+fp, 1)
    rec  = tp / max(tp+fn, 1)
    f1 = 2*prec*rec / max(prec+rec, 1e-9)
    return {
        "tp": tp, "fp": fp, "fn": fn, "tn": tn, "errors": errors,
        "precision": prec, "recall": rec, "f1": f1,
        "fires": tp + fp,
        "fire_rate": (tp+fp)/max(len(events),1),
        "hit_rate_when_fire": prec,
    }

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--candidate", required=True, help="path to candidate JSON")
    ap.add_argument("--dataset", default=str(DEFAULT_DATASET))
    ap.add_argument("--out", required=True)
    args = ap.parse_args()
    with open(args.candidate) as f: cand = json.load(f)
    rules = cand.get("rules", [])
    events = load_dataset(args.dataset)
    metrics = score_gate(events, rules)
    metrics["candidate_name"] = cand.get("name", "?")
    metrics["candidate_version"] = cand.get("version", 0)
    metrics["dataset_n"] = len(events)
    metrics["dataset_pos"] = sum(1 for e in events if e.get("label")==1)
    metrics["dataset_neg"] = sum(1 for e in events if e.get("label")==0)
    with open(args.out, "w") as f: json.dump(metrics, f, indent=2)
    print(json.dumps(metrics, indent=2))

if __name__ == "__main__":
    main()
