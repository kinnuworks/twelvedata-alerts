#!/usr/bin/env python3
"""Level 4 on the same candles, as the spec words it: "Values match the API on the same candles
within 0.5%."

For each symbol and interval it fetches the API's own recent candles (/time_series) and sends each
candle's close as one EVAL: tick at that candle's open time through POST /eval/ticks, the path
WebSocket prices take. The engine then builds exactly the API's candles. At the last few closed
candles it reads the engine's values from GET /users/{u}/rules/{r}/status and compares each one
with the API's own indicator value for that candle (sma, ema, rsi, macd and its lines, bbands and
its bands, roc). 400 candles of history make the start of every EMA and of Wilder's RSI irrelevant.

Usage: TWELVEDATA_API_KEY=... python3 evals/same_candles.py --url <engine>
Standard library only. About 7 credits per (symbol, interval). The rules it creates are deleted.
"""
import argparse, json, os, sys, time, urllib.parse, urllib.request
from datetime import datetime, timezone

INDICATORS = [
    ("sma", {"time_period": 20}, [None]),
    ("ema", {"time_period": 20}, [None]),
    ("rsi", {"time_period": 14}, [None]),
    ("macd", {}, ["macd", "macd_signal", "macd_hist"]),
    ("bbands", {"time_period": 20}, ["upper_band", "middle_band", "lower_band"]),
    ("roc", {"time_period": 9}, [None]),
]
API = "https://api.twelvedata.com"
HISTORY = 400    # candles replayed before the first comparison
CHECKPOINTS = 5  # closed candles compared per (symbol, interval)


def http(method, url, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.loads(r.read())


def api(path, **params):
    params["apikey"] = os.environ["TWELVEDATA_API_KEY"]
    out = http("GET", f"{API}/{path}?{urllib.parse.urlencode(params)}")
    if out.get("status") == "error":
        raise RuntimeError(f"{path}: {out.get('message')}")
    return out


def key(name, interval, params, output):
    inner = ",".join(f"{k}={v}" for k, v in sorted(params.items()))
    k = f"{name}({interval}" + (f",{inner}" if inner else "") + ")"
    return k + (f".{output}" if output else "")


def stamp(dt):
    return datetime.strptime(dt, "%Y-%m-%d %H:%M:%S").replace(tzinfo=timezone.utc)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", required=True)
    ap.add_argument("--symbols", default="BTC/USD,ETH/USD,EUR/USD")
    ap.add_argument("--intervals", default="1min,5min,1h")
    a = ap.parse_args()
    run = int(time.time()) % 100000
    user = f"same-candles-{run}"
    worst, rows, missing, created = 0.0, 0, 0, []
    print(f"{'symbol':9} {'indicator':40} {'candle':19} {'engine':>16} {'api':>16} {'diff %':>9}")
    try:
        for n, sym in enumerate(a.symbols.split(",")):
            for iv in a.intervals.split(","):
                ts = api("time_series", symbol=sym, interval=iv, outputsize=HISTORY + CHECKPOINTS + 1, timezone="UTC")
                candles = list(reversed(ts["values"]))  # oldest first; the last one may still be open
                ev = f"EVAL:SC{run}-{n}-{iv}"
                conds = []
                for name, params, outputs in INDICATORS:
                    for out in outputs:
                        ind = {"name": name, "interval": iv, **params}
                        if out:
                            ind["output"] = out
                        conds.append({"left": {"indicator": ind}, "op": "gt", "right": {"value": -1e18}})
                r = http("POST", f"{a.url}/users/{user}/rules", {"name": f"same candles {sym} {iv}", "symbols": [ev], "condition": {"any": conds}})
                created.append(r["rule_id"])
                tick = lambda c: {"symbol": ev, "price": float(c["close"]), "timestamp": stamp(c["datetime"]).isoformat().replace("+00:00", "Z")}
                first = len(candles) - CHECKPOINTS - 1  # the first candle compared
                http("POST", f"{a.url}/eval/ticks", {"ticks": [tick(c) for c in candles[:first + 1]]})
                ref = {name: {v["datetime"]: v for v in api(name, symbol=sym, interval=iv, outputsize=CHECKPOINTS + 5, timezone="UTC", **params)["values"]}
                       for name, params, _ in INDICATORS}
                for i in range(first, len(candles) - 1):
                    http("POST", f"{a.url}/eval/ticks", {"ticks": [tick(candles[i + 1])]})  # closes candle i
                    st = http("GET", f"{a.url}/users/{user}/rules/{r['rule_id']}/status")
                    checks = st["symbols"][0]["checks"]
                    when = candles[i]["datetime"]
                    for name, params, outputs in INDICATORS:
                        row = ref[name].get(when)
                        for out in outputs:
                            k = key(name, iv, params, out)
                            eng = next((c["left_value"] for c in checks if c["left"] == k), None)
                            want = row and float(row[out or name])
                            if eng is None or want is None:
                                missing += 1
                                print(f"{sym:9} {k:40} {when:19} {str(eng):>16} {str(want):>16}   missing")
                                continue
                            diff = abs(eng - want) / max(abs(want), 1e-12) * 100
                            worst = max(worst, diff)
                            rows += 1
                            print(f"{sym:9} {k:40} {when:19} {eng:16.8f} {want:16.8f} {diff:9.6f}")
                time.sleep(1)  # a few credits a second at most
    finally:
        for rid in created:
            http("DELETE", f"{a.url}/users/{user}/rules/{rid}")
    print(f"\ncompared {rows} values on the API's own candles, {missing} missing; worst relative difference {worst:.6f}% (spec: within 0.5%)")
    sys.exit(0 if missing == 0 and rows > 0 and worst <= 0.5 else 1)


if __name__ == "__main__":
    main()
