#!/usr/bin/env python3
"""Independent reference check for daily backtests. Standard library only.

  TWELVEDATA_API_KEY=... python3 evals/own/reference.py --url https://engine.example.com [--n 40] [--seed S]

What it does:
  1. Generates N random daily rules over stocks, ETFs, crypto and forex: comparisons of price,
     constants and 1day indicators (sma, ema, rsi, macd, bbands, roc, adx, stoch, willr, cci),
     all six operators, all/any nested up to depth 3, 1-3 symbols per rule. Thresholds are
     picked from each operand's own values in the window so rules fire some of the time.
  2. Creates each rule on the engine under user ref-<timestamp>, reads
     GET /users/{user}/rules/{id}/backtest?days=N, then deletes the rule.
  3. Computes the expected firings itself from Twelve Data's /time_series and indicator
     endpoints, following the organiser's spec (README, "Rule" and "Daily"):
       - only closed daily candles count; a trading day is a day with a daily candle from
         the API for that symbol; today's candle is dropped for crypto and forex, and for US
         stocks and ETFs it counts only after 16:00 New York time;
       - the window is the last N such candles; `price` is the candle's close; an indicator's
         value on a day is the API endpoint's value for that date, with the rule's parameters;
       - gt/gte/lt/lte compare that day's values; crosses_above is true when on the previous
         candle left <= right and on this one left > right (crosses_below the reverse);
         the previous candle of window day 1 is the candle before the window;
       - a missing value makes every comparison with it false;
       - all/any evaluate every child;
       - a rule fires on a day when its condition is true and was false on the previous day.
  4. Compares engine and reference per (symbol, date).

First-day handling: whether a condition that is already true on window day 1 fires depends on
how state before the window is treated, and an engine that ignores the candle before the window
for crossings could also see a different condition on day 1, which changes a firing on day 2.
So both sides drop every firing dated on window days 1 and 2 of that symbol. From day 3 on, a
firing depends only on the condition on that day and the day before, both inside the window,
so the comparison does not depend on the first day. Dropped firings are listed for information.
Engine alerts dated outside the window, for symbols not in the rule, or repeated are mismatches.

Credits: every API response is cached for the run; the script makes at most --per-minute calls
(default 150) per wall-clock minute, and sleeps to the next minute when the key's
api-credits-used header passes 400. It stops on HTTP 429 or a {"status": "error"} body.
The key is sent in the Authorization header and never printed.
"""
import argparse
import json
import os
import random
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from collections import Counter
from datetime import datetime, timezone
from zoneinfo import ZoneInfo

TD = "https://api.twelvedata.com"

STOCKS = ["AAPL", "MSFT", "NVDA", "AMZN", "JPM", "XOM"]
ETFS = ["SPY", "QQQ"]
CRYPTO = ["BTC/USD", "ETH/USD"]
FOREX = ["EUR/USD", "GBP/USD", "USD/JPY"]
SYMBOLS = STOCKS + ETFS + CRYPTO + FOREX
US_EQUITY = set(STOCKS + ETFS)

OPS = ["gt", "gte", "lt", "lte", "crosses_above", "crosses_below"]
OP_SHORT = {"gt": ">", "gte": ">=", "lt": "<", "lte": "<=", "crosses_above": "x>", "crosses_below": "x<"}

# Indicator operands the generator draws from: (name, params, output, family).
# family "px" is on the price scale (comparable with price and with each other).
INDICATORS = [
    ("sma", {"time_period": 10}, None, "px"),
    ("sma", {"time_period": 20}, None, "px"),
    ("sma", {"time_period": 50}, None, "px"),
    ("ema", {"time_period": 12}, None, "px"),
    ("ema", {"time_period": 20}, None, "px"),
    ("bbands", {"time_period": 20}, "upper_band", "px"),
    ("bbands", {"time_period": 20}, "middle_band", "px"),
    ("bbands", {"time_period": 20}, "lower_band", "px"),
    ("rsi", {"time_period": 14}, None, "osc"),
    ("rsi", {"time_period": 7}, None, "osc"),
    ("macd", {}, "macd", "macd"),
    ("macd", {}, "macd_signal", "macd"),
    ("macd", {}, "macd_hist", "osc"),
    ("macd", {"fast_period": 8, "slow_period": 21, "signal_period": 5}, "macd_hist", "osc"),
    ("roc", {"time_period": 10}, None, "osc"),
    ("roc", {"time_period": 5}, None, "osc"),
    ("adx", {"time_period": 14}, None, "osc"),
    ("stoch", {}, "slow_k", "osc"),
    ("stoch", {}, "slow_d", "osc"),
    ("willr", {"time_period": 14}, None, "osc"),
    ("cci", {"time_period": 20}, None, "osc"),
]
# Pairs of outputs that naturally cross each other.
LINE_PAIRS = [
    (("macd", {}, "macd"), ("macd", {}, "macd_signal")),
    (("stoch", {}, "slow_k"), ("stoch", {}, "slow_d")),
    (("bbands", {"time_period": 20}, "upper_band"), ("price",)),
    (("bbands", {"time_period": 20}, "lower_band"), ("price",)),
]


class Stop(Exception):
    """Stop the run with a clear message (429, API error, unreachable engine)."""


# ---------------------------------------------------------------- Twelve Data client

class TwelveData:
    def __init__(self, key, outputsize, per_minute=150, header_cap=400):
        self.key, self.outputsize = key, outputsize
        self.per_minute, self.header_cap = per_minute, header_cap
        self.cache = {}
        self.minute, self.in_minute, self.calls = None, 0, 0

    def _scrub(self, text):
        return str(text).replace(self.key, "***") if self.key else str(text)

    @staticmethod
    def _sleep_to_next_minute(why):
        wait = 60 - (time.time() % 60) + 1
        print(f"  [credits] {why}; sleeping {wait:.0f} s to the next minute", flush=True)
        time.sleep(wait)

    def _throttle(self):
        m = int(time.time() // 60)
        if m != self.minute:
            self.minute, self.in_minute = m, 0
        if self.in_minute >= self.per_minute:
            self._sleep_to_next_minute(f"{self.in_minute} calls this minute")
            self.minute, self.in_minute = int(time.time() // 60), 0

    def get(self, endpoint, params):
        ck = (endpoint, tuple(sorted(params.items())))
        if ck in self.cache:
            return self.cache[ck]
        query = dict(params, interval="1day", outputsize=self.outputsize)
        url = f"{TD}/{endpoint}?{urllib.parse.urlencode(query)}"
        shown = f"/{endpoint} {json.dumps(params, sort_keys=True)}"
        req = urllib.request.Request(url, headers={"Authorization": f"apikey {self.key}",
                                                   "User-Agent": "daily-reference-check"})
        body, used = None, None
        for attempt in range(4):
            self._throttle()
            try:
                with urllib.request.urlopen(req, timeout=40) as r:
                    used = r.headers.get("api-credits-used")
                    body = json.loads(r.read().decode())
                self.in_minute += 1
                self.calls += 1
                break
            except urllib.error.HTTPError as e:
                self.in_minute += 1
                self.calls += 1
                if e.code == 429:
                    raise Stop(f"Twelve Data returned HTTP 429 for {shown}: the key's credits for this "
                               f"minute are used up. Stopping.")
                text = self._scrub(e.read().decode(errors="replace"))[:300]
                if e.code >= 500 and attempt < 3:
                    time.sleep(5)
                    continue
                raise Stop(f"Twelve Data returned HTTP {e.code} for {shown}: {text}")
            except (urllib.error.URLError, TimeoutError, OSError) as e:
                if attempt < 3:
                    time.sleep(5)
                    continue
                raise Stop(f"Twelve Data unreachable for {shown}: {self._scrub(e)}")
        if not isinstance(body, dict) or body.get("status") == "error":
            msg = body.get("message") if isinstance(body, dict) else body
            code = body.get("code") if isinstance(body, dict) else "?"
            if isinstance(body, dict) and code == 429:
                raise Stop(f"Twelve Data answered 429 in the body for {shown}: {self._scrub(msg)}. Stopping.")
            raise Stop(f"Twelve Data error for {shown}: code {code}: {self._scrub(msg)}")
        self.cache[ck] = body
        try:
            if used is not None and int(used) > self.header_cap:
                self._sleep_to_next_minute(f"api-credits-used is {used} (> {self.header_cap})")
                self.minute, self.in_minute = int(time.time() // 60), 0
        except ValueError:
            pass
        return body


# ---------------------------------------------------------------- market data

class Market:
    """Closed daily candles and indicator values per symbol, from the API."""

    def __init__(self, td, days):
        self.td, self.days = td, days
        self._series = {}
        self._ind = {}

    def series(self, sym):
        """{'dates': [closed dates ascending], 'close': {date: float}}"""
        if sym in self._series:
            return self._series[sym]
        body = self.td.get("time_series", {"symbol": sym})
        meta = body.get("meta", {})
        tzname = meta.get("exchange_timezone") or "UTC"
        if sym not in US_EQUITY:
            tzname = "UTC"
        now = datetime.now(ZoneInfo(tzname))
        today = now.date().isoformat()
        after_close = (now.hour, now.minute) >= (16, 0)
        close = {}
        for v in body.get("values", []):
            d = str(v["datetime"])[:10]
            if d > today:
                continue
            if d == today and not (sym in US_EQUITY and after_close):
                continue  # today's candle is still open
            try:
                close[d] = float(v["close"])
            except (TypeError, ValueError, KeyError):
                continue
        dates = sorted(close)
        if len(dates) < self.days + 1:
            raise Stop(f"{sym}: only {len(dates)} closed candles, need {self.days + 1}; raise --outputsize")
        self._series[sym] = {"dates": dates, "close": close, "tz": tzname}
        return self._series[sym]

    def window(self, sym):
        """(day_before_window, [window dates])"""
        dates = self.series(sym)["dates"]
        return dates[-self.days - 1], dates[-self.days:]

    def indicator(self, sym, name, params):
        """{date: {output_key: float}}"""
        key = (sym, name, tuple(sorted(params.items())))
        if key in self._ind:
            return self._ind[key]
        body = self.td.get(name, dict(params, symbol=sym))
        out = {}
        for v in body.get("values", []):
            d = str(v.get("datetime", ""))[:10]
            row = {}
            for k, x in v.items():
                if k == "datetime":
                    continue
                try:
                    row[k] = float(x)
                except (TypeError, ValueError):
                    pass
            out[d] = row
        self._ind[key] = out
        return out


# ---------------------------------------------------------------- operands and conditions

def ind_parts(spec):
    name = spec["name"]
    params = {k: v for k, v in spec.items() if k not in ("name", "interval", "output")}
    return name, params, spec.get("output")


def operand_value(mk, operand, sym, date):
    """The operand's value on a closed daily candle, or None if missing."""
    if "value" in operand:
        return float(operand["value"])
    if "price" in operand:
        return mk.series(sym)["close"].get(date)
    if "indicator" in operand:
        name, params, output = ind_parts(operand["indicator"])
        row = mk.indicator(sym, name, params).get(date)
        if not row:
            return None
        if output:
            return row.get(output)
        if name in row:
            return row[name]
        return next(iter(row.values())) if len(row) == 1 else None
    return None  # unknown operand: comparisons with it are false


def compare(op, l, r, pl, pr):
    if op in ("gt", "gte", "lt", "lte"):
        if l is None or r is None:
            return False
        return {"gt": l > r, "gte": l >= r, "lt": l < r, "lte": l <= r}[op]
    if None in (l, r, pl, pr):
        return False
    if op == "crosses_above":
        return pl <= pr and l > r
    if op == "crosses_below":
        return pl >= pr and l < r
    return False


def evaluate(mk, node, sym, date, prev):
    """Condition on `date`, with `prev` the previous closed candle (for crossings)."""
    if "all" in node:
        results = [evaluate(mk, c, sym, date, prev) for c in node["all"]]  # every child
        return all(results)
    if "any" in node:
        results = [evaluate(mk, c, sym, date, prev) for c in node["any"]]
        return any(results)
    l = operand_value(mk, node["left"], sym, date)
    r = operand_value(mk, node["right"], sym, date)
    pl = operand_value(mk, node["left"], sym, prev) if prev else None
    pr = operand_value(mk, node["right"], sym, prev) if prev else None
    return compare(node["op"], l, r, pl, pr)


def leaves(node):
    if "all" in node or "any" in node:
        for c in node.get("all", node.get("any")):
            yield from leaves(c)
    else:
        yield node


def reference(mk, rule):
    """Per symbol: window, condition by date, firings by date (all window days)."""
    res = {}
    for sym in rule["symbols"]:
        before, win = mk.window(sym)
        cond = {before: None}
        prev = before
        for d in win:
            cond[d] = evaluate(mk, rule["condition"], sym, d, prev)
            prev = d
        fires = []
        for i, d in enumerate(win):
            if i == 0:
                if cond[d]:
                    fires.append(d)  # ambiguous: dropped from the comparison anyway
                continue
            if cond[d] and not cond[win[i - 1]]:
                fires.append(d)
        res[sym] = {"before": before, "window": win, "cond": cond, "fires": fires}
    return res


# ---------------------------------------------------------------- short forms

def fmt(x):
    if x is None:
        return "n/a"
    if abs(x) >= 1000:
        return f"{x:.2f}"
    if abs(x) >= 10:
        return f"{x:.4g}" if abs(x) < 100 else f"{x:.3f}"
    return f"{x:.6g}"


def short_operand(o):
    if "value" in o:
        return repr(o["value"])
    if "price" in o:
        return "price"
    if "indicator" in o:
        name, params, output = ind_parts(o["indicator"])
        p = ",".join(str(v) for _, v in sorted(params.items()))
        return f"{name}({p})" + (f".{output}" if output else "")
    return json.dumps(o)


def short(node):
    for k in ("all", "any"):
        if k in node:
            return f"{k}(" + ", ".join(short(c) for c in node[k]) + ")"
    return f"{short_operand(node['left'])} {OP_SHORT.get(node['op'], node['op'])} {short_operand(node['right'])}"


# ---------------------------------------------------------------- rule generator

def ind_operand(name, params, output):
    spec = {"name": name, "interval": "1day"}
    spec.update(params)
    if output:
        spec["output"] = output
    return {"indicator": spec}


def round_sig(x, sig=5):
    if x == 0:
        return 0.0
    from math import floor, log10
    digits = sig - int(floor(log10(abs(x)))) - 1
    return round(x, max(digits, 0) if abs(x) >= 1 else digits)


class Generator:
    def __init__(self, mk, rng):
        self.mk, self.rng = mk, rng

    def series_values(self, operand, sym):
        before, win = self.mk.window(sym)
        vals = [operand_value(self.mk, operand, sym, d) for d in [before] + win]
        return [v for v in vals if v is not None]

    def threshold(self, operand, sym, target_true, op):
        """A constant near the operand's own values so the leaf is true about target_true of the time."""
        vals = sorted(self.series_values(operand, sym))
        if not vals:
            return 0.0
        if op in ("gt", "gte"):
            q = 1 - target_true
        elif op in ("lt", "lte"):
            q = target_true
        else:
            q = self.rng.uniform(0.3, 0.7)
        q = min(max(q + self.rng.uniform(-0.1, 0.1), 0.03), 0.97)
        v = vals[int(q * (len(vals) - 1))]
        if "price" in operand and self.rng.random() < 0.2:
            return v  # an exact close: tests >= / <= on equality
        lo, hi = vals[0], vals[-1]
        jitter = (hi - lo) * self.rng.uniform(-0.02, 0.02)
        return round_sig(v + jitter, 6)

    def leaf(self, symbols, target_true):
        rng = self.rng
        op = rng.choice(OPS)
        kind = rng.choices(["threshold", "pair", "lines"], weights=[0.55, 0.25, 0.2])[0]
        if kind == "pair":
            px = [ind_operand(n, p, o) for n, p, o, fam in INDICATORS if fam == "px"] + [{"price": {}}] * 3
            a, b = rng.sample(px, 2)
            while json.dumps(a, sort_keys=True) == json.dumps(b, sort_keys=True):
                a, b = rng.sample(px, 2)
            return {"left": a, "op": op, "right": b}
        if kind == "lines":
            x, y = rng.choice(LINE_PAIRS)
            a = ind_operand(*x) if x[0] != "price" else {"price": {}}
            b = ind_operand(*y) if y[0] != "price" else {"price": {}}
            if rng.random() < 0.5:
                a, b = b, a
            return {"left": a, "op": op, "right": b}
        if rng.random() < 0.3:
            operand = {"price": {}}
        else:
            n, p, o, _ = rng.choice(INDICATORS)
            operand = ind_operand(n, p, o)
        sym = rng.choice(symbols)
        if rng.random() < 0.2:  # constant on the left: flip the operator's sense for the threshold
            flipped = {"gt": "lt", "gte": "lte", "lt": "gt", "lte": "gte"}.get(op, op)
            t = self.threshold(operand, sym, target_true, flipped)
            return {"left": {"value": t}, "op": op, "right": operand}
        t = self.threshold(operand, sym, target_true, op)
        return {"left": operand, "op": op, "right": {"value": t}}

    def group(self, symbols, depth, target_true):
        rng = self.rng
        kind = rng.choice(["all", "any"])
        child_target = 0.7 if kind == "all" else 0.25
        n = rng.randint(2, 3)
        kids = []
        for _ in range(n):
            if depth > 1 and rng.random() < 0.45:
                kids.append(self.group(symbols, depth - 1, child_target))
            else:
                kids.append(self.leaf(symbols, child_target))
        if depth > 1 and not any("all" in k or "any" in k for k in kids):
            kids[rng.randrange(n)] = self.group(symbols, depth - 1, child_target)
        return {kind: kids}

    def rule(self, idx):
        rng = self.rng
        k = rng.choices([1, 2, 3], weights=[0.5, 0.3, 0.2])[0]
        symbols = rng.sample(SYMBOLS, k)
        shape = rng.choices(["leaf", "d2", "d3"], weights=[0.3, 0.4, 0.3])[0]
        if shape == "leaf":
            cond = self.leaf(symbols, rng.uniform(0.3, 0.7))
        else:
            cond = self.group(symbols, 2 if shape == "d2" else 3, 0.5)
        return {"name": f"ref {idx:02d}", "symbols": symbols, "condition": cond}


# ---------------------------------------------------------------- engine client

def http(method, url, body=None, timeout=180, tries=6, pause=10):
    data = json.dumps(body).encode() if body is not None else None
    last = None
    for attempt in range(tries):
        req = urllib.request.Request(url, data=data, method=method)
        if data is not None:
            req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=timeout) as r:
                text = r.read().decode()
                return r.status, (json.loads(text) if text.strip() else None)
        except urllib.error.HTTPError as e:
            text = e.read().decode(errors="replace")
            try:
                payload = json.loads(text)
            except ValueError:
                payload = text
            if e.code >= 500 and attempt < tries - 1:
                last = (e.code, payload)
                time.sleep(pause)
                continue
            return e.code, payload
        except (urllib.error.URLError, TimeoutError, OSError) as e:
            last = (0, str(e))
            if attempt < tries - 1:
                time.sleep(pause)
                continue
    return last


def alert_date(v):
    if isinstance(v, (int, float)):
        return datetime.fromtimestamp(v / 1000 if v > 1e11 else v, timezone.utc).date().isoformat()
    s = str(v)
    if len(s) == 10:
        return s
    d = datetime.fromisoformat(s.replace("Z", "+00:00"))
    return (d if d.tzinfo else d.replace(tzinfo=timezone.utc)).astimezone(timezone.utc).date().isoformat()


class Engine:
    def __init__(self, base, user):
        self.base, self.user = base.rstrip("/"), user

    def u(self, path):
        return f"{self.base}/users/{urllib.parse.quote(self.user, safe='')}{path}"

    def create(self, rule):
        return http("POST", self.u("/rules"), rule, timeout=60)

    def backtest(self, rid, days):
        return http("GET", self.u(f"/rules/{urllib.parse.quote(rid, safe='')}/backtest?days={days}"))

    def delete(self, rid):
        return http("DELETE", self.u(f"/rules/{urllib.parse.quote(rid, safe='')}"), timeout=60)

    def rules(self):
        st, body = http("GET", self.u("/rules"), timeout=60)
        if isinstance(body, dict):
            body = body.get("rules", [])
        return body if isinstance(body, list) else []


def run_engine(eng, rule, days):
    """Returns (status_text, alerts list or None, extra info)."""
    for attempt in range(2):
        st, body = eng.create(rule)
        if st != 201 or not isinstance(body, dict) or not body.get("rule_id"):
            return f"create {st}: {json.dumps(body)[:200]}", None, {}
        rid = str(body["rule_id"])
        st, payload = eng.backtest(rid, days)
        eng.delete(rid)
        if st == 404 and attempt == 0:
            continue  # the engine restarted between create and backtest: create again
        if st != 200:
            return f"backtest {st}: {json.dumps(payload)[:200]}", None, {"rule_id": rid}
        alerts = payload.get("alerts", []) if isinstance(payload, dict) else payload
        info = {"rule_id": rid}
        if isinstance(payload, dict):
            if payload.get("errors"):
                info["errors"] = payload["errors"]
            if "days" in payload:
                info["days"] = payload["days"]
        return "ok", alerts if isinstance(alerts, list) else [], info
    return "backtest 404 twice", None, {}


# ---------------------------------------------------------------- comparison and report

def fmt_firings(counter):
    by = {}
    for (s, d), n in sorted(counter.items()):
        by.setdefault(s, []).extend([d[5:]] * n)
    return "; ".join(f"{s} {','.join(ds)}" for s, ds in by.items()) or "-"


def explain(mk, rule, ref, sym, date, eng_values):
    """Day-by-day values for one differing (symbol, date)."""
    lines = []
    r = ref.get(sym)
    if r is None:
        return [f"      {sym} {date}: symbol is not in the rule"]
    alld = [r["before"]] + r["window"]
    if date not in r["window"]:
        return [f"      {sym} {date}: outside the window {r['window'][0]}..{r['window'][-1]} "
                f"(closed candles: {'yes' if date in mk.series(sym)['close'] else 'no candle'})"]
    i = alld.index(date)
    prev, prev2 = alld[i - 1], (alld[i - 2] if i >= 2 else None)
    cond_prev = evaluate(mk, rule["condition"], sym, prev, prev2)
    cond_now = r["cond"][date]
    lines.append(f"      {sym} {date}: condition {prev}={cond_prev} -> {date}={cond_now}; "
                 f"reference fires: {cond_now and not cond_prev}")
    for lf in leaves(rule["condition"]):
        lp = operand_value(mk, lf["left"], sym, prev)
        rp = operand_value(mk, lf["right"], sym, prev)
        lp2 = operand_value(mk, lf["left"], sym, prev2) if prev2 else None
        rp2 = operand_value(mk, lf["right"], sym, prev2) if prev2 else None
        ln = operand_value(mk, lf["left"], sym, date)
        rn = operand_value(mk, lf["right"], sym, date)
        tp = compare(lf["op"], lp, rp, lp2, rp2)
        tn = compare(lf["op"], ln, rn, lp, rp)
        lines.append(f"        {short(lf):<46} {prev}: {fmt(lp)} vs {fmt(rp)} -> {tp}   "
                     f"{date}: {fmt(ln)} vs {fmt(rn)} -> {tn}")
    if eng_values is not None:
        lines.append(f"        engine values: {json.dumps(eng_values)[:400]}")
    return lines


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--url", required=True, help="engine base URL")
    ap.add_argument("--n", type=int, default=40, help="number of random rules")
    ap.add_argument("--seed", type=int, default=None)
    ap.add_argument("--days", type=int, default=30)
    ap.add_argument("--outputsize", type=int, default=100, help="candles per API call")
    ap.add_argument("--per-minute", type=int, default=150, help="max API calls per wall-clock minute")
    ap.add_argument("--json", default=None, help="write rules, engine and reference firings here")
    args = ap.parse_args()

    key = os.environ.get("TWELVEDATA_API_KEY")
    if not key:
        sys.exit("TWELVEDATA_API_KEY is not set")
    seed = args.seed if args.seed is not None else int(time.time())
    rng = random.Random(seed)
    td = TwelveData(key, args.outputsize, args.per_minute)
    mk = Market(td, args.days)
    user = f"ref-{int(time.time())}"
    eng = Engine(args.url, user)
    print(f"reference check: engine {args.url}, user {user}, n {args.n}, seed {seed}, days {args.days}")
    print("first-day handling: firings on window days 1 and 2 of each symbol are dropped from both sides")

    try:
        st, _ = http("GET", eng.u("/rules"), timeout=30)
        if st != 200:
            raise Stop(f"engine not reachable: GET /users/{user}/rules returned {st}")

        # 1. rules, regenerated (up to 4 times) when the reference never fires, kept that way 1 in 4
        gen = Generator(mk, rng)
        rules = []
        for i in range(1, args.n + 1):
            for attempt in range(5):
                rule = gen.rule(i)
                ref = reference(mk, rule)
                fires = sum(1 for s, r in ref.items() for d in r["fires"] if d not in r["window"][:2])
                if fires or attempt == 4 or rng.random() < 0.25:
                    break
            rules.append((f"R{i:02d}", rule, ref))
        print(f"generated {len(rules)} rules; Twelve Data calls so far: {td.calls}")
        for sym in sorted({s for _, r, _ in rules for s in r["symbols"]}):
            before, win = mk.window(sym)
            print(f"  window {sym:<8} {win[0]}..{win[-1]} ({len(win)} candles, compared from {win[2]})")

        # 2-4. engine backtests and comparison
        results = []
        matches = 0
        for rid, rule, ref in rules:
            status, alerts, info = run_engine(eng, rule, args.days)
            want_all = Counter((s, d) for s, r in ref.items() for d in r["fires"])
            dropped_dates = {(s, d) for s, r in ref.items() for d in r["window"][:2]}
            want = Counter({k: n for k, n in want_all.items() if k not in dropped_dates})
            got, got_dropped, values = Counter(), Counter(), {}
            if alerts is not None:
                for a in alerts:
                    try:
                        k = (str(a["symbol"]), alert_date(a["triggered_at"]))
                    except (KeyError, ValueError, TypeError):
                        k = ("<unparseable>", json.dumps(a)[:40])
                    values.setdefault(k, a.get("values") if isinstance(a, dict) else None)
                    if k in dropped_dates:
                        got_dropped[k] += 1
                    else:
                        got[k] += 1
            ok = alerts is not None and got == want
            matches += ok
            print()
            print(f"{rid}  {'MATCH' if ok else 'MISMATCH'}   engine {sum(got.values())}  reference {sum(want.values())}"
                  + ("" if status == "ok" else f"   ENGINE ERROR: {status}"))
            print(f"    rule:      [{', '.join(rule['symbols'])}] {short(rule['condition'])}")
            print(f"    engine:    {fmt_firings(got) if alerts is not None else '(no backtest)'}")
            print(f"    reference: {fmt_firings(want)}")
            if got_dropped or (want_all - want):
                print(f"    dropped (days 1-2): engine {fmt_firings(got_dropped)} | reference {fmt_firings(want_all - want)}")
            if info.get("errors"):
                print(f"    engine errors: {json.dumps(info['errors'])[:400]}")
            if not ok and alerts is not None:
                missing = sorted((want - got).elements())
                extra = sorted((got - want).elements())
                if missing:
                    print(f"    missing from engine: {missing}")
                if extra:
                    print(f"    extra or repeated in engine: {extra}")
                for sym, date in sorted(set(missing) | set(extra)):
                    for line in explain(mk, rule, ref, sym, date, values.get((sym, date))):
                        print(line)
            results.append({"id": rid, "rule": rule, "match": ok, "status": status,
                            "engine": sorted(got.elements()), "reference": sorted(want.elements()),
                            "engine_dropped": sorted(got_dropped.elements()),
                            "reference_dropped": sorted((want_all - want).elements()), "info": info})
            time.sleep(1)

        for r in eng.rules():  # anything left behind by a retry
            rid_ = str(r.get("rule_id", r.get("id", "")))
            if rid_:
                eng.delete(rid_)
    except Stop as e:
        print(f"\nSTOPPED: {e}")
        for r in eng.rules():
            rid_ = str(r.get("rule_id", r.get("id", "")))
            if rid_:
                eng.delete(rid_)
        sys.exit(2)

    print()
    print(f"Twelve Data calls: {td.calls}")
    print(f"reference: {matches}/{len(rules)} rules match")
    if args.json:
        with open(args.json, "w") as f:
            json.dump({"url": args.url, "user": user, "seed": seed, "days": args.days,
                       "matches": matches, "total": len(rules), "results": results}, f, indent=1)
    sys.exit(0 if matches == len(rules) else 1)


if __name__ == "__main__":
    main()
