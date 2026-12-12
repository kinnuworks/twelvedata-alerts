#!/usr/bin/env python3
"""Level 7 check on a running engine: hundreds of users with daily rules on hundreds of
instruments must stay within 610 credits a minute.

Creates USERS users with RULES daily rules each (price, RSI, SMA, MACD, Bollinger bands and
earnings through `field`) spread over about 200 instruments, then reads GET /stats every 5 s for
WATCH seconds and prints the credits used in each minute. Deletes every rule it made at the end.

    python3 evals/own/credits.py --url https://your-engine [--users 300 --rules 5 --watch 240]
Standard library only; needs no key (the engine spends its own credits).
"""
import argparse, json, random, sys, time, urllib.request
from concurrent.futures import ThreadPoolExecutor

STOCKS = """AAPL MSFT NVDA AMZN GOOGL META TSLA AVGO JPM V MA UNH XOM JNJ PG HD COST ABBV MRK CVX LLY PEP KO
ADBE CRM NFLX AMD INTC CSCO ORCL QCOM TXN IBM NOW INTU AMAT MU LRCX KLAC ADI SNPS CDNS PANW CRWD
WMT MCD NKE SBUX TGT LOW BKNG ABNB UBER DIS CMCSA T VZ TMUS CHTR BAC WFC C GS MS SCHW BLK AXP
SPGI MCO ICE CME PYPL COF USB PNC TFC MET PRU AIG CB PGR TRV ALL AFL HIG BRK.B PFE TMO DHR ABT
BMY AMGN GILD VRTX REGN ISRG SYK BSX MDT ZTS CI ELV HUM CVS MCK COR BA CAT DE HON GE RTX LMT NOC
GD UPS FDX UNP CSX NSC MMM EMR ETN ITW PH ROK CMI PCAR LIN APD SHW ECL NEM FCX DOW DD PPG NUE
COP EOG SLB OXY PSX MPC VLO KMI WMB OKE NEE DUK SO D AEP EXC SRE XEL PCG ED AMT PLD CCI EQIX PSA
O SPG WELL DLR AVB SPY QQQ IWM DIA VTI XLF XLK XLE XLV ARKK""".split()
OTHERS = "EUR/USD GBP/USD USD/JPY AUD/USD USD/CAD BTC/USD ETH/USD SOL/USD".split()


def http(method, url, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        raw = r.read()
        return json.loads(raw) if raw else {}


def condition(rng):
    ind = lambda name, **p: {"indicator": {"name": name, "interval": "1day", **p}}
    kinds = [
        {"left": {"price": {}}, "op": rng.choice(["gt", "lt", "crosses_above"]), "right": {"value": rng.choice([50, 100, 200, 400])}},
        {"left": ind("rsi", time_period=14), "op": rng.choice(["lt", "gt"]), "right": {"value": rng.choice([30, 70])}},
        {"left": {"price": {}}, "op": "crosses_above", "right": ind("sma", time_period=rng.choice([20, 50]))},
        {"left": ind("macd", output="macd_hist"), "op": "crosses_above", "right": {"value": 0}},
        {"left": {"price": {}}, "op": "lt", "right": ind("bbands", time_period=20, output="lower_band")},
        {"left": {"field": "earnings.earnings.0.surprise_prc"}, "op": "gt", "right": {"value": 5}},
    ]
    picks = rng.sample(kinds, rng.choice([1, 2]))
    return picks[0] if len(picks) == 1 else {rng.choice(["all", "any"]): picks}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", required=True)
    ap.add_argument("--users", type=int, default=300)
    ap.add_argument("--rules", type=int, default=5)
    ap.add_argument("--watch", type=int, default=240)
    ap.add_argument("--seed", type=int, default=1)
    a = ap.parse_args()
    rng = random.Random(a.seed)
    run = f"credits-{int(time.time())}"
    jobs = []
    for u in range(a.users):
        for i in range(a.rules):
            cond = condition(rng)
            has_field = "field" in json.dumps(cond)
            pool = STOCKS if has_field else STOCKS + OTHERS
            jobs.append((f"{run}-u{u}", {"name": f"load {i}", "symbols": rng.sample(pool, rng.choice([1, 2, 3])), "condition": cond}))
    symbols = {s for _, spec in jobs for s in spec["symbols"]}
    before = http("GET", f"{a.url}/stats")
    made, failed = [], []

    def create(job):
        user, spec = job
        try:
            return user, http("POST", f"{a.url}/users/{user}/rules", spec)["rule_id"], None
        except Exception as e:  # report every failure, never hide it
            return user, None, f"{spec['symbols']}: {e}"

    t0 = time.time()
    with ThreadPoolExecutor(16) as ex:
        for user, rid, err in ex.map(create, jobs):
            (made.append((user, rid)) if rid else failed.append(err))
    print(f"created {len(made)} daily rules for {a.users} users on {len(symbols)} instruments in {time.time() - t0:.1f} s; {len(failed)} failed")
    for f in failed[:5]:
        print("  failed:", f)
    try:
        per_min, worst = {}, 0
        start_total = before["credits"]["used_since_start"]
        end = time.time() + a.watch
        while time.time() < end:
            st = http("GET", f"{a.url}/stats")
            c = st["credits"]
            minute = time.strftime("%H:%M", time.gmtime())
            per_min[minute] = max(per_min.get(minute, 0), c["used_this_minute"])
            worst = max(worst, c["used_this_minute"])
            time.sleep(5)
        last = http("GET", f"{a.url}/stats")
        print("credits used in each minute (engine's own count, highest reading):")
        for m, n in per_min.items():
            print(f"  {m} UTC  {n}")
        print(f"highest minute {worst} of {last['credits']['per_minute']}; {last['credits']['used_since_start'] - start_total} credits in {a.watch} s; daily rules now {last['daily_rules']}")
        ok = worst <= last["credits"]["per_minute"] and not failed
    finally:
        with ThreadPoolExecutor(16) as ex:
            list(ex.map(lambda ur: http("DELETE", f"{a.url}/users/{ur[0]}/rules/{ur[1]}"), made))
        print(f"deleted {len(made)} rules")
    sys.exit(0 if ok else 1)


if __name__ == "__main__":
    main()
