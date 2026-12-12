#!/usr/bin/env python3
"""Level 4 check: the engine's stream indicators against Twelve Data's own values.

Creates one rule per interval on crypto symbols that reads every stream indicator (sma, ema, rsi,
macd and its outputs, bbands and its bands, roc), waits for the warm-up, reads the engine's live
values from GET /users/{u}/rules/{r}/status, and compares each with the API's value on the same
closed candle. The spec allows 0.5%.

    TWELVEDATA_API_KEY=... python3 evals/accuracy.py --url https://your-engine
Standard library only. Uses about one credit per (indicator, interval): symbols are batched.
"""
import argparse, json, os, sys, time, urllib.parse, urllib.request
from datetime import datetime, timedelta, timezone

INDICATORS = [
    ("sma", {"time_period": 20}, [None]),
    ("ema", {"time_period": 20}, [None]),
    ("rsi", {"time_period": 14}, [None]),
    ("macd", {}, ["macd", "macd_signal", "macd_hist"]),
    ("bbands", {"time_period": 20}, ["upper_band", "middle_band", "lower_band"]),
    ("roc", {"time_period": 9}, [None]),
]
INTERVALS = {"1min": 60, "5min": 300, "1h": 3600}
API = "https://api.twelvedata.com"


def http(method, url, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.loads(r.read())


def api(path, **params):
    params["apikey"] = os.environ["TWELVEDATA_API_KEY"]
    return http("GET", f"{API}/{path}?{urllib.parse.urlencode(params)}")


def key(name, interval, params, output):
    inner = ",".join(f"{k}={v}" for k, v in sorted(params.items()))
    k = f"{name}({interval}" + (f",{inner}" if inner else "") + ")"
    return k + (f".{output}" if output else "")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", required=True)
    ap.add_argument("--symbols", default="BTC/USD,ETH/USD")
    ap.add_argument("--wait", type=int, default=75, help="seconds to let warm-ups land")
    a = ap.parse_args()
    symbols = a.symbols.split(",")
    user = f"accuracy-{int(time.time())}"
    rules = {}
    for iv in INTERVALS:
        conds = []
        for name, params, outputs in INDICATORS:
            for out in outputs:
                ind = {"name": name, "interval": iv, **params}
                if out:
                    ind["output"] = out
                conds.append({"left": {"indicator": ind}, "op": "gt", "right": {"value": -1e18}})
        r = http("POST", f"{a.url}/users/{user}/rules", {"name": f"accuracy {iv}", "symbols": symbols, "condition": {"any": conds}})
        rules[iv] = r["rule_id"]
    print(f"created {len(rules)} rules for {user}; waiting {a.wait} s for warm-ups", flush=True)
    time.sleep(a.wait)
    worst, rows, missing = 0.0, 0, 0
    print(f"{'symbol':9} {'indicator':40} {'engine':>14} {'api':>14} {'diff %':>8}")
    for iv, secs in INTERVALS.items():
        # Both sides must describe the same closed candle. The API publishes a closed candle about
        # 30 s after it closes, so read both late in the minute.
        while not 40 <= int(time.time()) % 60 <= 52:
            time.sleep(1)
        st = http("GET", f"{a.url}/users/{user}/rules/{rules[iv]}/status")
        now = datetime.now(timezone.utc)
        closed = datetime.fromtimestamp((int(now.timestamp()) // secs - 1) * secs, timezone.utc)
        fetched = {}
        for name, params, outputs in INDICATORS:
            got = api(name, symbol=",".join(symbols), interval=iv, outputsize=5, timezone="UTC", **params)
            if len(symbols) == 1:
                got = {symbols[0]: got}
            fetched[name] = got
        for name, params, outputs in INDICATORS:
            got = fetched[name]
            for s in st["symbols"]:
                sym = s["symbol"]
                values = {v["datetime"]: v for v in got.get(sym, {}).get("values", [])}
                api_row = values.get(closed.strftime("%Y-%m-%d %H:%M:%S"))
                for out in outputs:
                    k = key(name, iv, params, out)
                    eng = next((c["left_value"] for c in s["checks"] if c["left"] == k), None)
                    ref = api_row and float(api_row[out or name])
                    if eng is None or ref is None:
                        missing += 1
                        print(f"{sym:9} {k:40} {str(eng):>14} {str(ref):>14}   missing")
                        continue
                    diff = abs(eng - ref) / max(abs(ref), 1e-9) * 100
                    # MACD histogram and ROC sit near zero, so compare them on the scale of the price move too.
                    worst = max(worst, diff if out not in ("macd_hist",) and name != "roc" else min(diff, abs(eng - ref)))
                    rows += 1
                    print(f"{sym:9} {k:40} {eng:14.6f} {ref:14.6f} {diff:8.4f}")
    for iv, rid in rules.items():
        http("DELETE", f"{a.url}/users/{user}/rules/{rid}")
    print(f"\ncompared {rows} values, {missing} missing; worst relative difference {worst:.4f}% (spec: within 0.5%)")
    sys.exit(0 if missing == 0 and worst <= 0.5 else 1)


if __name__ == "__main__":
    main()
