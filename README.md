# Tripwire

An alert engine for Twelve Data. Traders and AI agents describe market events as rules, the engine watches the market, and each rule notifies its owner exactly once per firing, across `kill -9`.

![The trader UI: the engine's own counters along the top, active rules with live lamps, alerts as they fire](design/out/readme-hero.png)

**Demo video (99 s):** https://youtu.be/R---idZE5Nk · **How it was built (81 s):** https://github.com/kinnuworks/twelvedata-alerts/releases/download/submission/how-tripwire-was-built.mp4

**Live:** https://tripwire-alerts-production.up.railway.app (UI at `/`, API description at [`/openapi.json`](https://tripwire-alerts-production.up.railway.app/openapi.json), counters at [`/stats`](https://tripwire-alerts-production.up.railway.app/stats))

**Try it in 30 seconds:** open the live URL. It opens on the trader `demo-desk`, whose rules (BTC and ETH momentum on 1-minute candles, a crypto MACD flip, a EUR/USD band break, oversold big tech on daily candles, earnings beats, fresh news) are watching the market now; their alerts appear as they fire, and each rule card shows how close its condition is.

**Proof, run by the organiser's own eval script:** Levels 1 and 2 pass on the live engine, 25 of 25 points ([`live-evals` runs on GitHub Actions](https://github.com/kinnuworks/twelvedata-alerts/actions/workflows/live-evals.yml), each naming the commit that `/health` reports), and the restart check R01 to R03 passed 15 of 15 after a real redeploy. Stream indicators match the API: 450 of 450 values within 0.000318% on the API's own candles sent through the tick path, and 60 of 60 within 0.0022% on candles built from live WebSocket ticks (spec: 0.5%; raw runs in [`evals/runs/`](evals/runs/)). Level 5: 3,000 rules and 10,000 ticks, every batch of 500 answered within 306 ms. Level 7: 1,500 daily rules for 300 traders on 186 instruments, at most 135 credits in any minute (limit 610). Level 8: a news rule alerts once per fresh item, never twice. Every level's proof is under [Levels](#levels).

**The three answers the task asks the README for:**
- *Finding rules for a tick:* a map from symbol to the rules that watch it, so a tick touches only its own symbol's rules; a symbol with 10,000 rules takes 0.53 ms a tick. [More](#how-rules-are-found-for-a-tick)
- *No duplicate alerts:* each alert is stored under the unique key (rule, symbol, firing number) in the same SQLite transaction as the rule's state, and after `kill -9` the engine resumes from that state. [More](#how-duplicate-alerts-are-prevented)
- *Credits:* one limiter at 610 a minute that follows the server's own count, daily data in batches of up to 120 symbols per call, and a `429` waits for the next minute. [More](#how-credits-are-spent)

## Run it

```bash
export TWELVEDATA_API_KEY=...   # REST and WebSocket
# optional: EVAL_TOKEN=...      # makes POST /eval/ticks require this Bearer token (open by default, as the organisers decided)
go run . serve                  # :8080, SQLite at data/tripwire.db (DB_PATH)
```

`go run . demo --url <engine>` gives any engine the same showcase trader. The API is public, as the organisers decided, so anyone can delete those rules: with `DEMO_USER=demo-desk` set, the engine puts back any that are missing every 10 minutes.

Or `docker build -t tripwire . && docker run -p 8080:8080 -v $PWD/data:/data -e TWELVEDATA_API_KEY tripwire`. In the container the engine runs under a small relaunch loop (`entrypoint.sh`), so `pkill -9 tripwire` inside it kills the engine for real and it comes back about a tenth of a second later: 119 to 122 ms from the kill to a healthy `/health`, over 5 kills on a laptop with an empty database.

Checks: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...` (CI runs the same on every push, `.github/workflows/ci.yml`), and the organiser's evals: `python3 evals/run_evals.py --url <engine>`. Load: `go run . loadtest --url <engine> --users 300 --rules 10 --symbols 500`.

## Levels

All nine are built. "Live" means checked against https://tripwire-alerts-production.up.railway.app on 12 Dec.

| Level | Status and proof |
|---|---|
| 1 Daily data: price and indicator rules via REST, `all`/`any`, `backtest` | Live: the organiser's public evals pass (validation 8/8, CRUD 5/5, daily 13/13). 80 random daily rules (10 indicators, all six operators, nesting up to 3 levels, 13 symbols) match an independent reference: `evals/own/reference.py`, runs in `evals/own/runs/` |
| 2 Stream: WebSocket prices, one alert per crossing, public URL, `/eval/ticks` | Live: stream evals 9/9; Level 1 + 2 score 25/25, median latency 0.000 s |
| 3 Restart: rules, alerts and stream survive `kill -9` | Live: after a real redeploy, `run_evals.py --after-restart` passes R01 to R03, 15/15; locally after `kill -9` too |
| 4 Indicators on the stream: candles from ticks, incremental `sma` `ema` `rsi` `macd` `bbands` `roc`, warm-up from `/time_series` | Live, on the same candles as the spec asks: `evals/same_candles.py` sends the API's own BTC/USD, ETH/USD and EUR/USD candles on 1min, 5min and 1h through the tick path (400 candles each), then reads every indicator and output at 5 closed candles: 450 of 450 values within 0.000318% of the API's (spec: 0.5%). `evals/accuracy.py` does the same on candles built from live WebSocket ticks on 1min, 5min and 1h: 60 of 60 within 0.0022% ([run](evals/runs/2026-12-12-level4-live-candles.txt)) |
| 5 Stream at scale: per-symbol rule index, bounded memory, sub-second latency | Live: `go run . loadtest --url <live>` put 3,000 rules from 300 generated trader ids on 500 `EVAL:` symbols (0 failed), then 10,000 ticks in batches of 500; every batch was evaluated, stored and answered within 306 ms including the network round trip, while live stream ticks kept a p99 of 0.512 ms, and the rules were deleted afterwards. Locally, `go run . loadtest`: 3,000 rules spread over 300 generated trader ids, 500 symbols, 10,000 ticks at about 44,500 ticks/s. Benchmarks (Apple M5): a tick through the full path with one rule takes 702 ns and allocates nothing; a symbol with 10,000 rules, 0.53 ms |
| 6 Fundamentals in daily rules (`field`, any endpoint) | Live: public fundamentals 3/3. `earnings` on an ETF or fund counts as a missing path, as the spec says, even where the API returns rows |
| 7 Thousands of instruments under the credit limit, 429 waits for the next minute | Live (`evals/own/credits.py`): 1,500 daily rules under 300 generated trader ids on 186 instruments cost 335 credits in 4 minutes, at most 135 in any minute (the limit is 610). Daily candles and indicators go out in batches of up to 120 symbols per credit; most of the rest is `/earnings`, one call per stock. The limiter follows the server's own credit count; on 429 every caller waits for the next minute (tests with a fake API) |
| 8 Earnings through `field`, news alerts once per item | Earnings: public case F01. News live: a news rule on AAPL, MSFT, NVDA and TSLA, watched for 5 minutes, fired 2 alerts for 2 distinct NVDA items from the last day and repeated neither. Tests for "fires once per new item" and "news from the last day fires once when a rule starts, older never" |
| 9 Trader UI | Live at `/`: opens on the showcase trader with the engine's own counters along the top (restarts, repeats refused, p99 tick latency, Twelve Data credits a minute, stream state); each rule card shows every comparison's live values with a lamp (`GET .../rules/{id}/status`); alerts arrive over server-sent events the moment they are stored, numbered by crossing; the builder makes a rule from chips and backtests it before you save it (`POST /users/{id}/backtest`); every state opens with `?state=` (empty, loading, error, draft, backtest). Checked by a scripted click-through at 1440 and 375 px |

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

## Stream timing

- `price` is checked on every tick; indicators on closed candles. A candle closes when the first tick of the next interval arrives. An interval with no ticks makes no candle, as the API has no candle for a period without trades.
- A crossing on an indicator is true only on the tick that closes the candle where it crossed; on the next ticks it's false, also inside an `all` with a price condition.
- The WebSocket stamps a price with its minute. The engine takes the moment it reads the event from the socket as the price's moment: that is `triggered_at`, and latency (`/stats`) is measured from it to `detected_at`, queue included. An `EVAL:` tick's moment is its own timestamp.
- An event stamped with an older minute corrects the close of the candle that closed last: its indicators redo that candle from their state before it, the current price stays the latest, and nothing fires, since that candle's closing tick has passed. `/stats` counts them as `candle_corrections`.
- Live symbols warm their indicators up from `/time_series` before their rules are checked. History stops before the candle the stream has open. The API adds a closed candle 15 to 35 s after it closes, so a warm-up whose newest candle is missing asks again. A 5-minute or longer candle is listed before its last minute is in, with the minute before's close (measured 12 Dec: +18 s stale, +40 s right, [`evals/runs/2026-12-12-api-candle-settle.txt`](evals/runs/2026-12-12-api-candle-settle.txt)), so within 60 s of such a candle closing the warm-up waits and asks again. `EVAL:` symbols have no history, so until an indicator has enough candles every comparison with it is false.

## How credits are spent

All REST calls go through one client and one limiter at 610 credits per wall-clock minute, which is how Twelve Data counts them. Every response carries `api-credits-used`; the limiter takes the server's count when it is higher than its own, so other clients on the same key can't push it over. Background work leaves 60 credits a minute free for backtests a trader is waiting on. On `429` the limiter marks the minute spent and every caller waits for the next minute. Nothing retries at once.

| Data | Calls | When |
|---|---|---|
| Stream prices | 0 REST credits (WebSocket) | always |
| Indicator warm-up | 1 `/time_series` (5,000 candles) per (symbol, interval) | when a stream rule first needs it; asked again after 10 s if the API hasn't yet published the newest closed candle (it lags about 30 s) |
| Daily candles | 1 `/time_series` per 120 symbols (batch request), shared by every rule and user | per new closed candle, cached 10 min |
| Daily indicators | 1 call to the API's own indicator endpoint per 120 symbols with the same (indicator, parameters) | same |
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
| `POST /users/{user_id}/backtest?days=30` | the same backtest for a rule that isn't saved: send the create body, nothing is saved |
| `GET /users/{user_id}/rules/{rule_id}/status` | the rule's live values: per symbol, each comparison's left and right value and whether it holds |
| `GET /users/{user_id}/alerts/stream` | server-sent events: each alert the moment it is stored (`since` or `Last-Event-ID` to resume) |
| `POST /eval/ticks` | feed ticks for `EVAL:` symbols through the stream path (open, as the organisers decided; set `EVAL_TOKEN` to require a Bearer token) |
| `GET /stats` | engine counters: p50/p99 latency of live stream ticks, restarts, repeats refused (`duplicates_blocked`), credits this minute, stream state |
| `GET /health` | liveness and the build's commit (`version`) |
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

A news rule is `{"left": {"news": {}}, "op": "gt", "right": {"value": 0}}`, optionally `{"news": {"contains": "dividend"}}`. News comes from Twelve Data's `/press_releases` for the symbol. Freshness is per rule: when a rule starts, items from the last 24 hours alert once and older items never do, even if other rules on the symbol handled them already; after that, every new item alerts once per rule (each rule's handled items are stored with its alerts in one transaction, so a restart can't repeat them).

`GET /users/{user_id}/rules/{rule_id}/status` shows how close a rule is to firing: per symbol, the price, every comparison with its current left and right values and whether it holds. `GET /users/{user_id}/alerts/stream` pushes each alert as a server-sent event the moment it is stored. Multi-output indicators take `"output"`: `macd_signal`, `macd_hist`, `upper_band`, `lower_band`.

## Code

```
main.go              calls cmd.Execute, nothing else
cmd/                 cobra run modes: serve, loadtest, demo
app/rule/            the rule language, CRUD (controller, service, repository)
  operand_*.go       one file per operand kind: value, price, indicator, field, news
  operator_*.go      one file per operator family
app/market/          stream engine (service), warm-up and WebSocket adapter (worker), eval ticks and states (repository)
  indicator/         one file per incremental indicator
app/daily/           backtests (service), live daily rules (worker), daily data with caches
app/news/            news rules (worker, repository)
app/alert/           alerts (controller, service, repository), the alert event stream
app/eval/            POST /eval/ticks
app/inspect/         a rule's live status
app/system/          /health, /stats
app/docs/            /openapi.json
platform/            twelvedata (REST, limiter, WebSocket), db (SQLite), httpx (middleware)
web/static/          the trader UI, embedded in the binary
```

To add an operand, write one `operand_x.go` that registers a parser and resolves from an environment interface. To add an operator, register it in one file. To add a stream indicator, write one file in `indicator/`. Validation messages and `/openapi.json` pick each one up from the registries.

`gin.New()` with an explicit chain (recovery, request id, slog logging, CORS). `log/slog` everywhere. Standard library tests only (`testing`, `httptest`). The backtest tests replay the organiser's own public daily cases offline against their candle snapshot. The engine tests check that a restarted engine fires exactly what an uninterrupted one does.

## Limits

On live data the engine builds 1-minute candles from the WebSocket's ticks. For some symbols (ETH/USD on 12 Dec) such a candle can close at a different price than the API's own 1-minute candle, and the 1-minute indicator then follows the candle the engine saw. Given the same candles, every value matches the API (Level 4 above).

A backtest reads `field` values from each fundamentals document as the API serves it today, on every day of the window: the API gives fundamentals as a current document, not a history by date. So a backtest of an earnings rule shows what today's report would have done on those days. Live checks read the document fresh at most a day old, as Level 7 asks.

## Checks

Raw output of each live run, with the command and the engine's version at the top: [`evals/runs/`](evals/runs/) (Level 3 restart, Level 4 same candles and live candles, Level 5 load, Level 7 credits, Level 8 news) and [`evals/own/runs/`](evals/own/runs/) (daily rules against an independent reference).

- `go test -race ./...`: every route has HTTP tests on a real SQLite file; the organiser's public daily and fundamentals cases run offline against their candle snapshot; engine tests cover restarts, deletes during firing, warm-up gaps and concurrent ticks.
- `go test -fuzz FuzzCompile ./app/rule`: 2,306,739 random rule bodies in 61 s, no panic, every rejection a 400 with a JSON path.
- `go test -bench . ./app/market`: tick cost by number of rules and symbols.
- CI (`.github/workflows/ci.yml`) runs gofmt, go vet, golangci-lint with default settings, and the race tests on every push.
- Against a running engine: `python3 evals/run_evals.py --url <engine> --cases evals/public_cases.json` (the organiser's), `TWELVEDATA_API_KEY=... python3 evals/same_candles.py --url <engine>` (Level 4: stream indicators on the API's own candles, about 63 credits), `TWELVEDATA_API_KEY=... python3 evals/accuracy.py --url <engine>` (the same on live WebSocket candles), `python3 evals/own/reference.py --url <engine> --n 40 --seed 11` (daily backtests against an independent reference).
