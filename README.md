# Tripwire

An alert engine for Twelve Data. Traders and AI agents describe market events as rules, the engine watches the market, and each rule notifies its owner exactly once per firing, across `kill -9`.

**Live:** https://tripwire-alerts-production.up.railway.app (UI at `/`, API description at [`/openapi.json`](https://tripwire-alerts-production.up.railway.app/openapi.json), counters at [`/stats`](https://tripwire-alerts-production.up.railway.app/stats))

## Run it

```bash
export TWELVEDATA_API_KEY=...   # REST and WebSocket
# optional: EVAL_TOKEN=...      # makes POST /eval/ticks require this Bearer token (open by default, as the organisers decided)
go run . serve                  # :8080, SQLite at data/tripwire.db (DB_PATH)
```

Or `docker build -t tripwire . && docker run -p 8080:8080 -v $PWD/data:/data -e TWELVEDATA_API_KEY tripwire`.

Checks: `./check.sh` (gofmt, go vet, golangci-lint, `go test -race ./...`), and the organiser's evals: `python3 evals/run_evals.py --url <engine>`. Load: `go run . loadtest --url <engine> --users 300 --rules 10 --symbols 500`.

## Levels

| Level | Status |
|---|---|
| 1 Daily data: price and indicator rules via REST, `all`/`any`, `backtest` | built; public validation, CRUD and all 13 daily cases pass |
| 2 Stream: WebSocket prices, one alert per crossing, public URL, `/eval/ticks` | built; eval-tick path tested; live stream check pending |
| 3 Restart: rules, alerts and stream survive `kill -9` | built; tested locally with `kill -9` |
| 4 Indicators on the stream: candles from ticks, incremental `sma` `ema` `rsi` `macd` `bbands` `roc`, warm-up from `/time_series` | built; comparison with the API's values pending |
| 5 Stream at scale: per-symbol rule index, bounded memory, sub-second latency | built; load test below |
| 6 Fundamentals in daily rules (`field`, any endpoint); `earnings` on an ETF or fund counts as a missing path, as the spec says, even where the API returns rows | built; all 3 public fundamentals cases pass offline |
| 7 Thousands of instruments under the credit limit, 429 waits for the next minute | built |
| 8 Earnings through `field`, and news alerts once per item | built; tested with a fake feed |
| 9 Trader UI | in progress |

## How rules are found for a tick

Every tick, from the WebSocket or from `POST /eval/ticks`, goes through one function, `market.Service.apply`, on one goroutine that owns all engine state. The engine keeps a map from symbol to the rules that watch it (`bySymbol`), so a tick touches only its own symbol's rules and never scans the rest. The same tick first rolls that symbol's candles: a candle closes when the first tick of the next interval arrives, and its close feeds the indicators. Each indicator is computed once per (symbol, interval, name, parameters) and shared by every rule that reads it. Memory per indicator is fixed by its period (ring buffers), and series nobody reads are dropped when their last rule goes.

Rules are trees of `all`, `any` and comparisons. Each comparison keeps its previous left and right values per symbol, so `crosses_above` is true only when the previous evaluation had `left <= right` and this one has `left > right`. Every node is evaluated on every tick, with no short-circuiting, so a crossing inside an `any` never misses a tick. A missing value (an indicator still warming up, a `field` path that doesn't exist) makes the comparison false and clears its previous value.

Twelve Data's WebSocket stamps each price with the minute of the quote (a price that arrives at 09:57:38 says 09:57:00). The engine uses that stamp to place the price in its candles, so they line up with the API's, and uses the moment the price arrived as the alert's `triggered_at`. `detected_at` minus `triggered_at` is then the time the engine itself took.

Daily rules (any `1day` indicator or `field`) run on closed daily candles instead: once when created, then once per newly closed candle per symbol. News rules run once per fresh news item.

## How duplicate alerts are prevented

- A rule fires when its condition goes from false to true. The first evaluation counts as coming from false, so an always-true rule fires once.
- Each (rule, symbol) counts its firings. An alert is stored under the unique key (rule, symbol, firing number), with `INSERT OR IGNORE`, in the same SQLite transaction as the state change that produced it. A firing is either fully saved or not at all, and saving it twice is impossible.
- After `kill -9`, live symbols restore each rule's "currently true" flag and firing count, so a condition that is still true doesn't fire again. Previous values for crossings are not restored: a crossing needs a fresh previous tick, so a stale value can never fake one.
- `EVAL:` symbols are rebuilt exactly. Every accepted eval batch is stored with its alerts in one transaction, and on start the engine replays the stored ticks through the same code path. Each rule sees only the ticks that arrived after it was created, so candles, indicators, crossings and firing numbers come back exactly as they were. The replay stores nothing new.
- The HTTP server listens before the replay starts, and the WebSocket reconnects with backoff (1 to 8 s) and resubscribes, well within 30 s.

## How credits are spent

All REST calls go through one client and one limiter at 610 credits per wall-clock minute, which is how Twelve Data counts them. Background work leaves 60 credits a minute free for backtests a trader is waiting on. On `429` the limiter marks the minute spent and every caller waits for the next minute. Nothing retries at once.

| Data | Calls | When |
|---|---|---|
| Stream prices | 0 REST credits (WebSocket) | always |
| Indicator warm-up | 1 `/time_series` (5,000 candles) per (symbol, interval) | when a stream rule first needs it |
| Daily candles | 1 `/time_series` per symbol, shared by every rule and user | per new closed candle, cached 10 min |
| Daily indicators | 1 call to the API's own indicator endpoint per (symbol, indicator, parameters) | same |
| Fundamentals | 1 call per (endpoint, symbol) | cached up to 6 h, so never older than a day |
| News | 1 `/press_releases` per symbol | every 2 min, slower when there are many symbols |

The daily runner works out when each symbol's next candle can close (midnight UTC for crypto and forex, the next weekday's US close for stocks) and fetches nothing before then. Hundreds of traders with rules on the same instruments cost the same as one.

## API

| Request | What it does |
|---|---|
| `POST /users/{user_id}/rules` | create a rule: `201 {"rule_id"}`, or `400 {"error": "<json path>: <what to fix>"}` |
| `GET /users/{user_id}/rules` | list rules |
| `DELETE /users/{user_id}/rules/{rule_id}` | delete a rule (its alerts stay) |
| `GET /users/{user_id}/alerts?since=` | alerts detected at or after `since`, oldest first |
| `GET /users/{user_id}/rules/{rule_id}/backtest?days=30` | what would have fired over the last N trading days |
| `POST /eval/ticks` | feed ticks for `EVAL:` symbols through the stream path |
| `GET /openapi.json` | the full schema, generated from the same registries the engine validates with |

```json
{
  "name": "EUR/USD above 1.085 with low RSI",
  "symbols": ["EUR/USD"],
  "condition": {"all": [
    {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 1.085}},
    {"left": {"indicator": {"name": "rsi", "interval": "5min", "time_period": 14}}, "op": "lt", "right": {"value": 40}}
  ]}
}
```

A news rule is `{"left": {"news": {}}, "op": "gt", "right": {"value": 0}}`, optionally `{"news": {"contains": "dividend"}}`. News comes from Twelve Data's `/press_releases` for the symbol. When a rule starts, items from the last 24 hours count as fresh and alert once; older items never do; after that, every new item alerts once (stored under the item's id, so a restart can't repeat it).

`GET /users/{user_id}/rules/{rule_id}/status` shows how close a rule is to firing: per symbol, the price, every comparison with its current left and right values and whether it holds. `GET /users/{user_id}/alerts/stream` pushes each alert as a server-sent event the moment it is stored. Multi-output indicators take `"output"`: `macd_signal`, `macd_hist`, `upper_band`, `lower_band`.

## Code

```
main.go              calls cmd.Execute, nothing else
cmd/                 cobra run modes: serve, loadtest
app/rule/            the rule language, CRUD (controller, service, repository)
  operand_*.go       one file per operand kind: value, price, indicator, field, news
  operator_*.go      one file per operator family
app/market/          stream engine (service), warm-up and WebSocket adapter (worker), eval ticks and states (repository)
  indicator/         one file per incremental indicator
app/daily/           backtests (service), live daily rules (worker), daily data with caches
app/news/            news rules (worker, repository)
app/alert/           alerts (controller, service, repository)
app/eval/            POST /eval/ticks
platform/            twelvedata (REST, limiter, WebSocket), db (SQLite), httpx (middleware)
web/static/          the trader UI, embedded in the binary
```

To add an operand, write one `operand_x.go` that registers a parser and resolves from an environment interface. To add an operator, register it in one file. To add a stream indicator, write one file in `indicator/`. Validation messages and `/openapi.json` pick each one up from the registries.

`gin.New()` with an explicit chain (recovery, request id, slog logging, CORS). `log/slog` everywhere. Standard library tests only (`testing`, `httptest`). The backtest tests replay the organiser's own public daily cases offline against their candle snapshot. The engine tests check that a restarted engine fires exactly what an uninterrupted one does.
